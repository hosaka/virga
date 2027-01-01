# Environments

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

An environment is one virtual cluster: its machines, its network and its layers. It is the Incus project `virga-<name>`, named after its topology unless another name is given, and it lasts until `virga env delete <name>`. A test that fails leaves its environment as the failure left it.

## Its state lives in Incus

Everything Virga knows about an environment is on its project, as `user.virga.*` config keys, and its lock is a profile in the project, below. No local file can disagree with what Incus holds, and an environment on a remote Incus server needs nothing copied.

| Key | What it holds |
|---|---|
| `user.virga.owned` | Virga's mark, [The substrate](2026-12-29-substrate-design.md). The bridge carries it too. |
| `user.virga.schema` | the version of this table |
| `user.virga.id` | a random id from its creation, which operation records name |
| `user.virga.topology` | the topology the environment was created from, replaced by the setup's at each restore by key, [Layers and the cache](2026-12-29-layers-design.md) |
| `user.virga.release` | the pinned release, [Releases](2026-12-29-incusos-releases-design.md): the one the environment was installed on, after a restore the one the layer was built on, and after a reinstall the one the other nodes run, [Faults](2026-12-29-faults-design.md). An update doesn't change it. |
| `user.virga.interface` | the name of the network interface that the nodes were installed with, after a restore the one in the layer's manifest, and `uplink` when the project has none. A reinstall that would give a node another name is refused, [Installing IncusOS](2026-12-29-installing-incusos-design.md#the-seeds). |
| `user.virga.subnet` | the /24 its test LAN uses, [The topology](2026-12-29-topology-design.md) |
| `user.virga.host` | the host settings it was created with: the storage pool and Secure Boot |
| `user.virga.layer` | the name and key of the layer its machines currently run from, none while a restore runs |
| `user.virga.manifest.<layer>.<key>` | a layer's manifest, [Layers and the cache](2026-12-29-layers-design.md) |
| `user.virga.kept.<module>` | what a module keeps, [The model and checks](2026-12-29-model-and-checks-design.md) |
| `user.virga.from` | the directory `virga/` was in when the environment was created, or the working directory of a `virga` without one |
| `user.virga.use` | who used the cluster last since its layer was put there, below: the command, whether a test ran it, and when |
| `user.virga.continue` | `waiting` while a test waits on a person, set by the test, then `continued`, set by `virga env continue`. The test removes it once it goes on or gives up, and a restore removes it, [The harness](2026-12-29-harness-design.md). |
| `user.virga.lost` | the nodes a fault destroyed, a JSON array of their names, sorted, [Faults](2026-12-29-faults-design.md) |
| `user.virga.client.certificate`, `user.virga.client.key` | the client certificate the nodes trust, and its key |

The client key is on the project because whoever can reach the project can already run commands in its nodes through the agent. Keeping the key elsewhere would protect nothing. It is a throwaway key, made for this environment and trusted by nothing else.

Layers are snapshots of the environment's machines and volumes, so an environment's cache lives and dies with it. [Layers and the cache](2026-12-29-layers-design.md) has the keys.

`virga env create` makes the machines and installs them, so it ends at `installed` with the nodes running. `--layer` names a layer above it to build to, [Layers and the cache](2026-12-29-layers-design.md). `--layer empty` is a usage error, since the machines of `empty` have no system to start.

- **A name that is taken is refused** with exit code 2 before the pool or anything else is touched, and the error names `virga env delete <name>`. It is checked again inside the lock: the project is the lock of an environment not made yet, since Incus creates a project of one name once. Of two creates of one name the loser is refused the same way, and is never told to delete the winner's environment.
- **The names `local` and `images` are refused.** An environment's cluster is a remote under the environment's name in every client configuration Virga writes, [The adapter](2026-12-29-adapter-design.md). The Incus client keeps the remote name `local` for itself, and `images` is the public image server there. `virga env create` refuses either with exit code 2 before it asks for the host, and `harness.Start` fails the test before it touches anything. The name is the environment's, so a topology with such a name is created under another one.
- **An environment that doesn't exist is refused** with exit code 2 wherever a command names one, and the error names `virga env create <name>` and `virga env list`. `virga env delete` is the exception: it says the environment doesn't exist and exits 0.

`virga env list` shows whether each environment runs: `running`, `stopped`, `2 of 3 running` for one of which some machines run, and `no machines`. After its release, its nodes and its subnet it shows when the oldest of its machines was created, the directory it was created from and who holds its lock. It has a `-` for the directory of an environment that an earlier Virga created.

The release a layer is built on is the one `--release` or `VIRGA_RELEASE` names, else the environment's own, the recorded one. `virga env rebuild <layer> --release` pins the environment to another release and builds from `installed` up. The snapshots of the old release stay, for `virga env snapshot prune` to delete. A reinstall after an update changes the recorded release, [Faults](2026-12-29-faults-design.md), and with it the key of `installed` where no release is named, so the layers built before the update are no longer current.

`virga env create` and `harness.Start` end with the environment running. `virga env rebuild`, `virga env snapshot create` and `virga env snapshot restore` leave it stopped, and say that `virga env start` starts it.

## Work done by hand

A test starts by putting a layer back, which replaces the cluster in the environment. So the environment records who used its cluster last, and a test refuses to replace one that was last used by hand, before it changes anything.

- **An operation counts as work by hand** from its first change on, a detached one too. A dry run, a check, a refused operation and one that finds nothing to do don't count. A resume of what a test's operation began leaves the cluster the test's, since a failed test names that resume as the way on.
- **`virga env shell` counts where nothing is recorded yet.** On what a test left it doesn't, since such a shell is there to look at a failure and would otherwise block the next run, so the next test replaces what was changed there. It records nothing on an environment another process holds.
- **What Virga can make again doesn't count,** so `virga env create`, `start`, `stop`, `reinstall`, `rebuild` and `virga env snapshot restore` record nothing. Putting a layer back removes the record.
- **`virga env snapshot create` removes a record of work by hand,** since the layer keeps that work.
- **An environment with a layer taken by hand isn't created again** for a test either. A stale `empty` asks for that, [Layers and the cache](2026-12-29-layers-design.md), and it deletes every layer the environment has. `c.Snapshot` still replaces a layer of its own name on the same layer, [Layers and the cache](2026-12-29-layers-design.md).
- **The refusal names what would go,** the cluster, the layers that `virga env snapshot create` took, or both, and the ways on: give the tests another environment with `VIRGA_ENV`, or let them replace all of it with `virga test --replace`, which sets `VIRGA_REPLACE=1`. It names `virga env snapshot create` too where that would keep the work. A test doesn't ask, since `go test` gives it no terminal.

## Stopping and starting

`virga env stop` and `virga env start` run `virga cluster poweroff` and `poweron`, [cluster](2026-12-29-module-cluster-design.md), and stop and start the machines through the host. Where the spec of either names a command, the command carries it out, [Operations](2026-12-29-operations-design.md). The harness stops and starts an environment the same way, and there a command that the scenario binds to either does, [The harness](2026-12-29-harness-design.md).

- **`virga env stop`** runs the poweroff when the nodes form a cluster, deciding that and planning the poweroff from one observation, then stops every machine that still runs, within 2 minutes and then by force. A poweroff that refuses changes nothing, and its error names `virga env stop --force`, as `virga env snapshot create`'s does. A first poweroff refuses a member that isn't `Online`, one whose machine was stopped behind Virga's back for one.

  An observation also has no cluster when none of the members gives a list of the members, as without a quorum. So before it runs no poweroff, the stop sends every running node one more `GET /1.0`, all at once. It waits up to 30 seconds for all of them to answer, and ends at the first that answers clustered. When all say that they aren't clustered there is nothing to power off, and nothing is said. Otherwise the line `env <env>: no poweroff` says why:
  - `the nodes are in a cluster that didn't list its members`. A member that lost the quorum while it ran gives this one, since it still answers `GET /1.0`. The database leader still gives the list for a moment after the others went down. A stop in that moment runs the poweroff, which refuses, since nothing answers at their addresses.
  - `Virga can't tell whether the nodes are a cluster: `, and then what each of them answered.

  Both end with `so Virga stops no app itself and keeps no list of them for the next power-on`. The machines are then stopped through the host. Incus itself starts the apps again that ran when their member went down, unless their `boot.autostart` says otherwise. The stops at the end of a layer's build and in `virga env snapshot create` say it too.
- **`virga env stop --force`** stops every machine at once and runs no operation, as a power cut does. It is the way out of an environment whose poweroff refuses.
- **`virga env start`** starts every stopped machine, then asks each node's own Incus every 10 seconds whether it is clustered, since a clustered node that starts answers only once its database has a quorum. That is the wait `the nodes say whether they are a cluster`, which prints its report whenever it changes, as a wait does. A round ends at the first node that answers clustered, and a timeout gives the last whole round's report. A member that lost the quorum while it ran still answers clustered, and then the next wait, for poweron's gates, lasts until the quorum is back.
- **Once one node answers that it is clustered,** `virga env start` waits until poweron's gates hold, as the wait `the gates of cluster.poweron hold`, so a gate that refuses on a list Incus can't read yet is waited out, then runs the poweron planned from the observation they held on. A list that comes and goes after a reboot can't refuse it then. It runs none once every node has answered that it isn't. A real `virga cluster poweron` still refuses at once.
- **The poweron waits until every member reaches the others,** once every member is online, [cluster](2026-12-29-module-cluster-design.md). This is the wait `every member reaches the others`, within 2 minutes, and every operation that starts a member has it. Each member the cluster lists is asked `GET /1.0?target=<other>` for every other, each request within 30 seconds, every 2 seconds until all are answered. A member's Incus remembers which members it couldn't reach and looks again at a heartbeat, every 10 seconds. After a cold start two members can therefore both be `Online` while one still refuses to pass a request to the other, [Assumptions about upstream](../../UPSTREAM.md), and poweron's own wait reads every member through a single one, which doesn't show it. A node that isn't a member isn't asked.

  A member this machine can't dial is passed over when another member reached it in the same round, since Virga can use a real cluster through one address, and a wait that failed there would fail an update that worked. That one address needn't be a member's own, a forwarded port isn't. So when this machine can dial no member at all, the address that answered passes on a request to each of them instead, unless it is the address of a member that is left out.

  A member's reboot has the wait `<member> and the others reach each other` once the member is back, [incusos](2026-12-29-module-incusos-design.md). It asks the same way, among that member and the others that are `Online`, and only a failure between the member and another one counts. But the address that answered passes requests on even when it is the address of a member that isn't waited for. That member just gave the list, so it is up, and on a resume of a roll it can be `Evacuated` and the only way to the others.

  A member that the wait `every member reaches the others` leaves out is neither asked nor asked for:

  | Where | Leaves out | Why |
  |---|---|---|
  | `virga cluster poweron`, and `virga env start` through it | none | Its first wait holds once every member answers. If a lost node is still a member, `virga env start` refuses before the poweron starts. |
  | `virga env start` after a poweron that a command carried out | none | The start refused before the command ran if a lost node was still a member, so no member is lost here. |
  | `virga cluster bootstrap` | none | Every member is a node it joined itself. |
  | `virga cluster join` | the members the plan's model has as `Offline`, and those it has as `Evacuated`, `Evacuating` or `Restoring` at whose address nothing answered, but never the node that joins | It has no gate on the other members, so a join beside a dead member does its work and has to end. Incus never lists a member as `Offline` that was under maintenance when it went down, so there the address decides. A resume rebuilds the plan from the recorded model, [Operations](2026-12-29-operations-design.md), so it leaves out the same members. A join run again for a node that is a member already can find that node `Offline`, and it is the one to wait for. A member that goes down after the plan was made isn't left out. The join then fails on the wait with its work done, until the member is back or the operation is abandoned, and its text says so, [cluster](2026-12-29-module-cluster-design.md). |
  | `virga incusos reboot` | none | Its gate wants every other member online and ready, on a resume too. |
  | `virga incusos update` | none | Its gate wants every member online, on a resume too. |
  | `c.Start(node)` of the harness | the nodes still recorded as lost | Their machines are down. With half of the nodes or more lost there is no quorum, and it doesn't wait at all. Nodes that say they are no cluster, as from the layer `installed`, have no members to wait for. |
- **After a poweron that a command carried out** the start itself waits until every member reaches the others, since none of the plan's waits ran. The members may still be starting then, so the wait has what is left of the 15 minutes below, and 2 minutes at least. When it times out, a start run again is not refused, since a command keeps no record, and runs the command again.
- **The two waits before the poweron share 15 minutes,** counted from when the start begins. The start ends with a wait until every node is ready. A timeout of the two or of one of the poweron's own, or a remedy of one that changes nothing, prints the diagnosis, and its error names the ways out, one that stops nothing first:
  - One of the two, or the one after a command, ends with `virga env start <env> run again waits on and stops nothing. virga env stop --force <env> stops its machines, as a power cut does`.
  - One of the poweron's own waits leaves the poweron unfinished, which refuses another `virga env start`. It names `virga operation resume <id>` and `virga operation abandon <id>`, as every unfinished operation does, and then ends with the sentence on `virga env stop --force`.
- **A lost node is left down,** [Faults](2026-12-29-faults-design.md): its machine isn't started, it isn't asked whether it is clustered and it isn't waited for, and a line names the lost nodes and `virga env reinstall <node> <env>`. The poweron needs every member online, so the start refuses it while a lost node is still a member. The wait for poweron's gates ends with this refusal at the first observation that lists the members, also when a command carries out the poweron. The error names `virga cluster remove <node> --env <env>` for each such node, and then the start again. The exit code is 1 when the start started a machine, and 2 when every machine ran already and nothing changed. No operation starts, so none is left unfinished, and `virga cluster remove` can run at once.
- An environment that is stopped already is left as it is, and a start on one that runs only runs the poweron again. An interrupt cancels a machine's stop or start, as it does a wait.

## One process at a time

A virtual cluster belongs to the process that is using it. That process holds the environment's lock, a profile named `virga-lock` in the project. Its config key `user.virga.holder` names the holder's host, its process id, its command and when it started, and no instance uses the profile.

Taking the lock creates the profile. Incus creates a profile of one name in a project once, inside the transaction that writes it, so two processes can't both succeed. Releasing the lock deletes the profile, and deleting the environment deletes it with the project.

The lock isn't a key on the project. Incus checks a project update's ETag before the transaction that writes the update, so two updates with the same ETag can both succeed. Checked against Incus at `b2f925d`.

- A process that finds the lock held refuses with exit code 2 and says who holds it.
- A lock whose holder is a process on this host that no longer exists is taken over, with a line saying so. The takeover deletes the old profile and creates a new one, which two processes arriving together could both do, so it is best effort.
- Any other stale lock needs `virga env unlock <name>`.

A run's tests go one at a time against its environment, and the lock is why a second `go test` on the same environment refuses instead of corrupting the first.
