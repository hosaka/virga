# Phase 12: Virga on a cluster that runs already

A repository whose cluster was built without Virga starts to use it. Its topology comes from the cluster, its infrastructure code runs on a virtual copy, and Virga says before an update what that changes. Today the topology can't describe every such cluster, the code may have to be changed or worked around, and the way in is by hand.

The stages are in the order in which they hold up a test of the repository's code on a virtual cluster, each with a plan of its own. 12a and 12b come first. 12d is last and needs 12a, since an import is only as good as what the topology can describe. 12c needs none of the others, so it can come before them.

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
- **The recorded models under `test/models/` weren't replaced as a whole.** They got only the `source` of each pool entry that was read, with the value that recording runs of the system tests and of the two examples observed. The reason is that 13 unit tests of `incusos`, `linstor` and `ovn` hold only on what the earlier runs happened to have: no `boot_id`, an update offer, the nodes where LINSTOR placed the replicas, and the member that leads. Phase 12b takes this up, [Phase 12b](#phase-12b-code-that-brings-linstor-s-controller).

**Proven by:**

- `TestClusterStorageNode` of the area `cluster`, on a virtual cluster with one node whose drives the others lack. Its topology has two pools that differ from node to node, one that bootstrap creates and one with `created_by: code`. A third pool, `late`, is in `local` on every node and has `created_by: code` too. After the bootstrap the first pool is `Created` on every member, on the storage that the topology gives it there. The storage of the other two is on every node, a volume in `local` has its quota, and the cluster has neither of the two pools.
- The same test then does what a repository's code does. It defines the second pool on each member with the topology's source and creates it, and it creates an Incus pool `local` on `local/incus`, all through the API. The cluster is healthy, with the check on the sources, and Incus gives each of these three pools the source that a table in the test has.
- A node in `in_local` is then lost, removed and installed again. The test defines `late` on the two members that are left, so the pool is `Pending` while the node joins. The join goes through. The node has its own source again for each of the three pools above, and the volume of the first pool has its quota again. `late` is `Unknown` on the node and has no source there, its volume is there, and `cluster.PoolSources` passes.
- The test then defines `late` on the node and creates it, as the code's next apply does. The cluster is healthy, and `late` is `Created` on every member.
- Unit tests of what the gate `topology` refuses and of the source that `Settings.Source` returns.
- Decide tests of a join on a recorded model: the gate on members that differ in a source, each refusal for a pool that the section lacks, a join while a pool is `Pending` for the cluster, and one while a pool is `Errored` for the cluster and `Pending` on each member.
- Unit tests of the check, on `clustered.json` with sources that differ. `cluster.Healthy`, with the check, also holds on `linstor.json` and `ovn.json`, the models of the two examples, each with its own topology.

## Phase 12b: code that brings LINSTOR's controller

**The problem:** bootstrap asks for LINSTOR's controller while the founder is the only member, [linstor](2026-12-29-module-linstor-design.md). Infrastructure code that was written for a complete cluster may create the pools and networks on every member first and the controller after them, and then not even the controller's part can be applied at that moment. `examples/cluster-linstor` gets around it, since its controller and the controller's profile need nothing of the other members. A repository whose code can't do that needs a stand-in, which makes the controller some other way on virtual clusters alone, and what the virtual copy runs isn't what the real cluster runs.

The same order keeps LINSTOR off a cluster that has its members already. A linstor section added to its topology fails at `create the Incus pool <pool>`, [linstor](2026-12-29-module-linstor-design.md).

The module that brings the controller is also longer than its work. One that answers a single hook with a single step still has `Name`, `Reads`, `Observe`, `DecodePart` and `Checks`, [The module interface](2026-12-29-module-interface-design.md), and the last three do nothing in it. `examples/cluster-linstor` runs its commands in the controller's instance with about 35 lines of its own, where `cluster.Exec` takes one call, as `examples/cluster-ovn` has it. People copy an example as it is, and keep both.

**Delivers:**

- **A repository tests the code its real cluster runs, without a stand-in for the controller.** Or its author learns from the docs, before they write a module, that the code has to be able to create the controller on a single member.
- **A module with one job is its hook, its step and little else,** and `examples/cluster-linstor` shows it that way, with `cluster.Exec`.
- **The linstor section takes `created_by: code`,** beside its `pool`, with the meaning that 12a gives the key on a pool of the cluster section. Bootstrap then leaves the Incus pool on LINSTOR to the repository's code. 12a doesn't deliver it, because leaving that pool to the code changes the moment of its creation, and that order is what this stage's plan settles.
- **The recorded models are recorded again as a whole.** The unit tests of `incusos`, `linstor` and `ovn` hold on models that are recorded again as `docs/TESTING.md` describes, and the models under `test/models/` are then recorded that way. 12a gave them only the source of each pool, because 13 of these tests hold only on what one earlier run happened to have, [Phase 12a](#phase-12a-a-pool-differs-from-node-to-node).
- **Two small things in `cluster` that the review of 12a found and left.** The doc comment of `Pool.Status` names `Errored` as a status of a pool on a member. By Incus's code at v7.8.0, Incus sets `Errored` for the cluster alone, so the comment names only the statuses that a member can have. The cluster section also drops an empty entry in `pools` without a word, and the gate `topology` refuses such an entry, as it refuses a pool without a name.

**Its plan settles:**

- Which of the two it is: a cluster that is formed with all its nodes first and gets LINSTOR afterwards, or the order as it is and docs that say so early.
- What LINSTOR takes on a cluster that has its members. Each would need its storage, its satellite and its own definition of the Incus pool before the pool is created.
- Whether every bootstrap then goes that way or a repository chooses, and which layer has LINSTOR. Today that is `clustered`, [Layers and the cache](2026-12-29-layers-design.md).
- Whether a linstor section that is added to the topology of a running cluster comes with it.
- How a module leaves out the methods that do nothing in it.

**Proven by:** `examples/cluster-linstor`, whose scenarios pass with the shorter module. If the plan changes the order, also a scenario whose code creates its networks on every member first and the controller after them, applied as it is.

## Phase 12c: a status for each module

**The problem:** `virga status` shows the IncusOS release that runs and the one that is staged. Of LINSTOR it has the two checks and no version, no pin and no controller. The version on each node's disk, the pins and the controller's version are in `--format json` alone. The version that the coming update brings is only in the plan of `virga incusos update`, [linstor](2026-12-29-module-linstor-design.md). Whether it differs from the controller's decides if the repository needs a module that upgrades the controller. The pins alone mislead here, since they look as if an update left LINSTOR as it is, and the update lifts them to stage the new satellite.

**Delivers:** a status for each module, a table and what belongs to no single row beside it. `virga linstor status` shows at a glance:

- the LINSTOR version of every node, and whether the node pins it
- the controller's version
- the LINSTOR version of the coming update

**Its plan settles:**

- Which modules have more to show than their columns in `virga status`, and what.
- How a status reads what the coming update brings. `virga status` asks no images server today, only an update does, [incusos](2026-12-29-module-incusos-design.md). The status also has to say when that couldn't be read.
- What it says of a satellite that still runs another version than the one on its node's disk, since the model has only the latter.
- What `csv` has of the part beside the table.

**Proven by:** tests of the output on recorded models, `test/models/linstor.json` for one, and `TestUpdateMovesLINSTOR` of `examples/cluster-linstor`: before its update the status names the version that the nodes and the controller have after it.

## Phase 12d: Virga starts from a running cluster

**Delivers:** `virga init --cluster <remote>`. It does everything `virga init` does, [Command line interface](2026-12-29-cli-design.md), with the topology read from the cluster in place of the reference topology, so nobody writes the first one by hand. It is one command, and there is no separate `import` or `adopt`. The README describes this way in beside the one for a new virtual cluster.

**It reads the cluster and not the infrastructure code.** The code for the Incus provider describes what runs in the cluster and not the machines. Node names are in it only as `target` values, mostly behind variables and `for_each`, so reading them means evaluating the code or opening the state, which holds secrets. `virga status --cluster` reads a real cluster without a topology already, and a topology can be written back to YAML, [The topology](2026-12-29-topology-design.md). So the import is that reading, saved as a file:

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
  - which files of values the root has, `*.auto.tfvars` for one, since the seam manifest has to name each, [Working with your HCL](2026-12-29-seam-design.md)
  - which providers it needs
  - where member names are written into resources instead of a placement file
- **`virga status` compares the topology with the cluster.** Without this stage it compares the source of each pool alone, [Phase 12a](#phase-12a-a-pool-differs-from-node-to-node).
- **The comparison shows a quota that differs from `local_quota`, and it fails nothing.** IncusOS sets a quota at a volume's creation alone, so only a new volume corrects it, [Phase 12a](#phase-12a-a-pool-differs-from-node-to-node). The import reads each volume's quota for the same key.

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
- What it does with a pool whose storage has other names than 12a's two, `<pool>/incus` on a node with drives and `local/<pool>` on a node in `in_local`. The question is the same for both kinds of node.
- What it writes for `created_by`, since the cluster doesn't say who created a pool.

**Proven by:** a round trip. `virga status --cluster` with the written topology reports no difference from the cluster. The test names a virtual cluster by a remote, as it would a real one. Unit tests of the list of secret fields, of the names left in their place and of the refusal of `virga incusos media`.
