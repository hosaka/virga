# Phase 12: Virga on a cluster that runs already

A repository whose cluster was built without Virga starts to use it. Its topology comes from the cluster, its infrastructure code runs on a virtual copy, and Virga says before an update what that changes. Today the topology can't describe every such cluster, the code may have to be changed or worked around, and the way in is by hand.

The stages are in the order in which they hold up a test of the repository's code on a virtual cluster, each with a plan of its own. 12a and 12b come first. 12d is last and needs 12a, since an import is only as good as what the topology can describe. 12c needs none of the others, so it can come before them.

## Phase 12a: a pool differs from node to node

**The problem:** Incus wants every pool on every member and lets only a few of its keys differ between them, `source` among them. So where one node holds the drives of a pool, each of the others contributes a small volume on its boot drive, in IncusOS's own pool `local`. The cluster module's section can describe neither half, [cluster](2026-12-29-module-cluster-design.md). Its pools are on drives that every node has, and none can be a volume in `local`.

Incus can have a pool named `local` too, and the topology has no place for it either. IncusOS makes it, on `local/incus`, when a node has no Incus seed or one that asks for the defaults. Virga's seeds switch the defaults off, [Installing IncusOS](2026-12-29-installing-incusos-design.md) and [incusos](2026-12-29-module-incusos-design.md), so a node that Virga installs has IncusOS's pool of that name and not Incus's.

This is where it fails, as read in the code and not tried:

- **A join** answers Incus with the source of each pool that the topology lists, and of another one only where a module of the repository does, [cluster](2026-12-29-module-cluster-design.md). For a ZFS pool without a source Incus takes a loop file on the node, `FillConfig` in `internal/server/storage/drivers/driver_zfs.go` at 7.8.0.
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

## Phase 12b: code that brings LINSTOR's controller

**The problem:** bootstrap asks for LINSTOR's controller while the founder is the only member, [linstor](2026-12-29-module-linstor-design.md). Infrastructure code that was written for a complete cluster may create the pools and networks on every member first and the controller after them, and then not even the controller's part can be applied at that moment. `examples/cluster-linstor` gets around it, since its controller and the controller's profile need nothing of the other members. A repository whose code can't do that needs a stand-in, which makes the controller some other way on virtual clusters alone, and what the virtual copy runs isn't what the real cluster runs.

The same order keeps LINSTOR off a cluster that has its members already. A linstor section added to its topology fails at `create the Incus pool <pool>`, [linstor](2026-12-29-module-linstor-design.md).

The module that brings the controller is also longer than its work. One that answers a single hook with a single step still has `Name`, `Reads`, `Observe`, `DecodePart` and `Checks`, [The module interface](2026-12-29-module-interface-design.md), and the last three do nothing in it. `examples/cluster-linstor` runs its commands in the controller's instance with about 35 lines of its own, where `cluster.Exec` takes one call, as `examples/cluster-ovn` has it. People copy an example as it is, and keep both.

**Delivers:**

- **A repository tests the code its real cluster runs, without a stand-in for the controller.** Or its author learns from the docs, before they write a module, that the code has to be able to create the controller on a single member.
- **A module with one job is its hook, its step and little else,** and `examples/cluster-linstor` shows it that way, with `cluster.Exec`.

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
