# Phase 13: a node is replaced

A node that is lost for good is removed, installed again and joined under its name, whatever the cluster runs. The topology is the source of truth for what that takes, and Virga doesn't look at what the node ran to decide. On plain Incus it is the cluster module's part alone. On a cluster with LINSTOR linstor adds its part. On one with OVN ovn adds its own, by the cluster's `network.ovn.northbound_connection`, [ovn](2026-12-29-module-ovn-design.md).

Each kind of cluster has one row that proves its replacement:

| Cluster | Stage | Row |
|---|---|---|
| plain Incus | 13b | `TestClusterRemoveAndRejoin` |
| with LINSTOR | 13c | a scenario of `examples/cluster-linstor` |
| with OVN | 13d | a scenario of `examples/cluster-ovn` |

The stages are built in this order, each with a plan of its own. 13c and 13d need 13b, since both examples have a `physical` network and Incus refuses a join to such a cluster until then. They don't need each other.

**Virga has no step for tofu's state.** A lost node can stay lost for days, and applies go on meanwhile. The provider takes what went with the member out of the state by itself, [Assumptions about upstream](../../UPSTREAM.md). One thing doesn't come back by an apply: the entry of a per-member network, since tofu would create it and Incus refuses that for a network that is there. The examples' roots import it, 13c. So a root applies whole also while a member is gone, once it is removed.

## Phase 13a: the removal is exact

This stage is built, and [cluster](2026-12-29-module-cluster-design.md), [incusos](2026-12-29-module-incusos-design.md), [Real clusters](2026-12-29-real-clusters-design.md) and [Environments](2026-12-29-environments-design.md) have what it brought. The problem below is that of a Virga without the stage, and "today" in this section means the same Virga.

**Delivers:** fixes to the removal and to what leads to it:

- **The note on an untried fallback listener is exact.** The incusos node says which of its listeners were tried. In a cluster where the others' listeners have fixed ports and the lost member's a random one, the member is tried only on the others' ports and no note says its own wasn't. The note and the gate are the only guards before a forced removal. A decide test on a model with mixed ports.
  - `incusos.FallbackUntried` is true today only when no node reports a port. It becomes true whenever the member's own port isn't known and nothing answered for the member, also when other nodes report ports.
  - The note names the ports that were tried on the member's host, and says that the member's own port isn't known.
- **An instance whose volume list failed doesn't read `has no volume`.** On a dead member its pools come from the volume lists alone, [cluster](2026-12-29-module-cluster-design.md), so with none listed and a list failed, whether its data is kept isn't known, and its line says so. A decide test of such an instance.
  - The line is the one for an instance whose pools weren't read, when the instance has no pool and `VolumesUnread` isn't empty.
- **A module's connection reaches a member that answers.** `Target.Cluster` tries the remote's addresses in order, so a module read after the core waits out a stalled first address, about 5 seconds each on a real cluster. A test whose first address hangs.
  - The target remembers the address that answered last, and `Target.Cluster` tries that address first. Two other ways were weighed. A race of all the addresses on each call opens a connection to every member for each read. A connection that the core hands to each module changes the module API.
  - The address is tried first only while it is among the candidates of the call: `Entries`, or the members online in an environment. So after a removal or a repoint a remembered address that is gone costs nothing.
  - One run has one target, and each observation and each `Target.To` copies it. The modules observe at the same time. So the memory is one value behind a pointer that every copy shares, and it is safe for parallel reads and writes. `module.Observe` makes it on the run's target before it copies the target.
  - The core seeds the memory. It reads every candidate at once and takes the first that answers as a member, so it knows that address, and the first module read doesn't stall either. This changes no module API.
  - A target that no observation used has no memory, and `Target.Cluster` tries its addresses in order as before.
- **The repoint leaves a system-wide remote alone and says so.** The client's save drops a remote from the global configuration, while the step says it repointed it. A test with a global remote.
  - The step saves nothing for such a remote.
  - The remote still has the removed member's address. Virga's own module reads start at the server that answered last, so the cost is with the incus client and with the scripts and the tofu that Virga starts with the remote. The incus client stops at the first address that works, so it walks past the removed member's address when that one is first. The step's output names that cost, the address, and the file of the system-wide configuration to take it out of.
- **The majority gate counts an `Evacuated` voter that answers.** It counts only `Online` voters, so a live evacuated one counts as missing, which errs safe. A decide test.
  - A dead member keeps `Evacuated`, so the status alone doesn't count. The gate guards a forced removal, and to count a voter that isn't alive is the unsafe side.
  - The voter counts when its own Incus answered at its address and says that it is in a cluster: `Answers` is true, `Unread` is empty and `Clustered` is true in the cluster module's part. An accepted connection alone doesn't count. The code reads `Clustered` for such a member: `observeNode` asks every node of the model for `GET /1.0` at its own address once the address accepts a connection, whatever the member's status.
  - Where no member's address is asked, as through one forwarded port, an `Evacuated` voter stays uncounted.
- **`virga env start` refuses before the power-on when a lost node is still a member.** The environment knows its lost nodes, and the observation its gates wait on shows which of them are members. Waiting out poweron's 15 minutes for one tells the person nothing new, and leaves an unfinished poweron that `virga operation abandon` has to clear before `virga cluster remove` can run, [Environments](2026-12-29-environments-design.md). The start refuses once that observation shows a lost member, with exit code 1 since its machines are started, and names `virga cluster remove <node> --env <env>`. A second `virga env start` then runs the poweron. Its help says the same. A test with a lost member: the start refuses at its first observation of the cluster, leaves no unfinished operation, and starts once the member is removed.
  - The start first asks each node whether the nodes are a cluster, and that answer has no list of the members. Its first observation of the cluster is the first round of the wait for the power-on's gates. The refusal ends that wait at once, before the operation starts, so no operation is recorded.
  - The exit code follows the rule that the start has today: 1 when the start started a machine, and 2 when every machine ran already and nothing changed.
- **The model marks what it lacks for an instance on a member that can't be reached.** Incus lists it without its config, [cluster](2026-12-29-module-cluster-design.md), so its `cluster.evacuate` and boot priorities are empty. Nothing reads them for such an instance yet, and a module's removal part that does would take the empty value for a default. A decide test on a recorded model with a dead member reads the mark.
  - The mark is the field `ConfigUnread` of `cluster.Instance`. It is true when Incus gave no config at all for the instance.
  - The status `Error` isn't the test. Incus builds the entry of such an instance with the name, the project, the type, the location and the status `Error` only, but an instance that Incus read can have that status too. An instance that Incus read always has `volatile` keys, so an absent config is the sign. The comment of the field gives this reason.

**Proven by:** the tests these items name, and the areas `cluster` and `env`. `just test system cluster env` passed, 20 of 20 tests. With two environments at once it took 29 minutes, of which `cluster` took 26 minutes and `env` 7 minutes. The run had the new test `TestClusterStartRefusesALostMember`. An earlier run of `TestClusterRemoveAndRejoin` alone, with `VIRGA_RECORD` set, recorded `test/models/lost.json` and `removed.json` again.

## Phase 13b: a node of a plain cluster is replaced

**Delivers:** a join to a cluster that has `physical` networks, as every example has one.

- **A join answers for the cluster's networks,** the `parent` of a `physical` one, [cluster](2026-12-29-module-cluster-design.md). Incus refuses a join that doesn't, and by then it has made the node's local pool in the node's own Incus, so every later try fails with `Config key "source" is cluster member specific` until that pool is deleted there.
  - The join answers with the interface that the topology names, in the list `networks` of the cluster module's section. A gate refuses a cluster that has a `physical` network the list lacks, before anything changed.
  - A virtual node has one interface, `uplink`, whatever the real one's is called. The stage decides what a join answers there.
- **The clear step deletes a pool that an earlier, failed join left** in the node's own Incus.

**Proven by:** `TestClusterRemoveAndRejoin` on a cluster with a `physical` network. The node is lost, removed, installed again and joined with its drive wiped. The join fails once after Incus made the pool, and goes through when it is run again. A decide test of the gate.

## Phase 13c: a node of a cluster with LINSTOR is replaced

**Delivers:** linstor's part in `virga cluster remove`, as [linstor](2026-12-29-module-linstor-design.md) has it, and the rebuild after it.

- **The rebuild** reinstalls the node and joins it again, with the wipe of the drives that hold its old pools, the cluster module's and linstor's. No run has rebuilt one, and the stage shows what [linstor](2026-12-29-module-linstor-design.md) rests on there: that LINSTOR still lists the storage pool of a node that is `OFFLINE`, that `linstor node lost` takes a node that was reinstalled, and that IncusOS's import takes a pool that failed to load at boot, [Assumptions about upstream](../../UPSTREAM.md).
- **Two things aren't known:** whether `linstor node lost` takes a node whose satellite is `ONLINE`, as a member whose pool failed to load may have it, and what Incus does when its resource group is in LINSTOR already. If LINSTOR refuses to lose such a node, the satellite has to be off or the node down for the command, and the node up again for the run after it.
- **LINSTOR's leftovers of a node name the command that clears them,** `virga cluster remove <node>`, in place of `linstor node lost <node>`: the refusal of `register <node> in LINSTOR`, the gate `LINSTOR lists no old storage pool on <node>` and `Synced`. The command takes a node of the topology that isn't a member too, as after a join that was given up. A decide test of each.
- **`Synced` and the member that leaves.** Since phase 12b `Synced` fails for a member of the cluster that LINSTOR doesn't list, [Phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#between-the-controller-and-the-setup). A removal that takes the member out of LINSTOR before it takes it out of the cluster fails that rule between the two steps. The gates are judged before the first step, so only a wait, a postcondition or a `virga status` in between meets it. The stage picks the order of the two steps with that in view, or lets the rule pass over the member that the operation removes. A decide test of the state between the steps.
- **The replicas come back by a command that Virga names,** `linstor resource-group adjust <group>`, [linstor](2026-12-29-module-linstor-design.md). A decide test of a model with a volume below its place count.
- **A node installed again has the modules' part of its seeds, and a test fails when it hasn't.** `virga env reinstall` in `cli/shell.go` and `c.Reinstall` in `harness/harness.go` hand the run's modules to the install. No test fails when one of them stops, and the node then comes back without `incus-linstor`. For a layer's build, `runtime/layers.go`, only the run of `examples/cluster-linstor` shows it.
- **The root imports the per-member network of a member that joined later.** `examples/cluster-linstor` and `examples/cluster-basic` declare an `import` for `incus_network.uplink_member`, with the id `<name>,target=<member>`, which the provider takes for networks. No row replaces a node of `cluster-basic`. Its lines are the same, and the rows of 13c and 13d prove them.
- **Who is a member is the cluster's to say.** The way to weigh first: the root reads the members with the provider's data source `incus_cluster`, [Assumptions about upstream](../../UPSTREAM.md), and has no input for them. The list then follows a removal and a join by itself, for an operator and in a test, whose facts have every node of the topology and don't say which are members, [Working with your HCL](2026-12-29-seam-design.md). The READMEs' rule on when to take a member out of `members` goes with the input.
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

## Phase 13d: a node of a cluster with OVN is replaced

**Delivers:** ovn's part in `virga cluster remove`, as [ovn](2026-12-29-module-ovn-design.md) has it, and a central in the place of the lost one.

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

## Contract depth

The three sections below are passages from the designs of the modules, and each says in its first line that it is at contract depth. Such a passage has what the part must do, its gates and steps, and the upstream facts it rests on. Its internals are written when its stage is planned. The module API is designed against LINSTOR's and OVN's parts in removing a node from the start, so filling them in later doesn't change it.

## From the design of the cluster module

At contract depth, with phase 13b, [Phase 13b: a node of a plain cluster is replaced](#phase-13b-a-node-of-a-plain-cluster-is-replaced): a list `networks` beside `pools` names each `physical` network of the cluster and the interface that is its `parent` on every member. A join answers Incus with it, and a gate refuses the join while the cluster has a `physical` network that the list lacks.

## From the design of the linstor module

Its part in removing a node is at contract depth, and its internals are written when the roadmap reaches it.

**In remove,** at contract depth, with phase 13c, [Phase 13c: a node of a cluster with LINSTOR is replaced](#phase-13c-a-node-of-a-cluster-with-linstor-is-replaced):

| Hook | What linstor adds |
|---|---|
| remove gates | the member's satellite isn't `ONLINE`. LINSTOR only loses a node it can't reach. |
| remove | mark the node lost in LINSTOR, done when LINSTOR doesn't list it |
| remove postconditions | LINSTOR no longer lists the node |

- **The part is planned whenever the topology has the linstor section,** whatever LINSTOR has of the member.
- **A node of the topology that isn't a member can be removed too.** `virga cluster remove <node>` then clears what LINSTOR still lists of it, as after a join that was given up.
- **A controller that gives no lists doesn't hold up the removal,** since it may have been lost with the member and can be made elsewhere only once the member is gone. The removal then goes on without linstor's part, and a note says to run the same command again once a controller answers.
- **The replicas don't come back by themselves.** After `linstor node lost` a volume stays below its place count until `linstor resource-group adjust <group>`, seen on a rehearsal. Virga names that command, with the group of each Incus pool that has such a volume, and doesn't run it. The removal names it, and so does the join of the node after it, since a place count of all the nodes has room only then. `Synced` doesn't show the gap: it holds with one replica left.

## From the design of the ovn module

The part in removing a node is at contract depth and comes with phase 13d, [Phase 13d: a node of a cluster with OVN is replaced](#phase-13d-a-node-of-a-cluster-with-ovn-is-replaced).

### Its part in removing a node

At contract depth: a gate that the other centrals keep a majority, then the lost member's central is kicked from both rafts and its chassis deleted. The operation's record has which server and which chassis were the member's.

- **The part is planned whenever `network.ovn.northbound_connection` is set,** whatever the member ran.
- **A central in the lost one's place is your repository's to make.** It has to be told of one that is left, the first central too. The first created the databases, and a new one in its place that isn't told of another starts empty databases of its own.
