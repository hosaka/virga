# The model and checks

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed).

The model is the typed state of one cluster at one moment. Operations decide from it, checks judge it, and `virga status` prints it. It has a core the engine owns and one part per loaded module that observes.

## The core

The engine's `model.Cluster` holds what the Incus API says about any cluster, and nothing a module could be loaded without:

| Field | What it holds | From |
|---|---|---|
| `Topology` | the cluster's description as it was given, [The topology](2026-12-29-topology-design.md), without any node's `hardware`. Empty when a real cluster is read without one. | the setup, or the environment's project |
| `Nodes` | by name: every node of the topology and every member, each with the address it's reached at, a member's own and else the topology's. A node that isn't a member of its formed real cluster has the certificate of its own that it is held to as well, [Real clusters](2026-12-29-real-clusters-design.md). | the member list, the topology and what the node presents |
| `Server` | the server's version, its cluster-wide config keys, the address of the member that answered and the fingerprint of the cluster's certificate, which names a real cluster, [Operations](2026-12-29-operations-design.md). Absent until the cluster is formed, and while no member gives the list of its members. | `GET /1.0` |
| `MembersUnread` | why a cluster that answered gave no list of its members, as without a quorum. Empty when the list was read, and when no cluster answered. | `GET /1.0/cluster/members` |
| `Members` | by name: address, roles, status and its message, architecture, failure domain, groups | `GET /1.0/cluster/members` |

A model with a `Server` has its member list. A formed cluster has a member, so a list that comes back empty counts as one that wasn't read. Every check that goes through the members takes their names from `Cluster.MemberNames`, which fails when the list wasn't read, so a check can't hold because it had no member to ask. The gates that hold without the list are a resume's, [incusos](2026-12-29-module-incusos-design.md) and [cluster](2026-12-29-module-cluster-design.md), and they go by the plan's members.

A node is a machine. A member is a node that Incus counts in the cluster. Before bootstrap a model has nodes and no members, and a node about to join is a node and not yet a member. Module parts that hold something per machine are keyed by node name, so `virga status` works on a single installed node and bootstrap can gate on nodes that are no one's members yet.

The topology is in the model because a plan is decided from the model and the arguments alone, and bootstrap and join decide from the description.

A topology whose nodes have addresses, [The topology](2026-12-29-topology-design.md), describes one real cluster, and the binary may be pointed at another whose members have the same names. So a member is reached at the address its cluster lists for it, whatever the topology says, and the topology's address is for a node that is no member. Such a node presents a certificate of its own, which [Real clusters](2026-12-29-real-clusters-design.md) has the rules for. An environment's nodes are reached at the addresses the environment gave them, and those of a bootstrap that has no remote yet at the topology's.

A member's status is what Incus reports: `Online`, `Offline`, `Evacuated`, `Evacuating`, `Restoring` or `Blocked`. The core's types are Virga's own, not Incus's `shared/api` structs, so a new Incus major version doesn't change the import path of every module.

## Module parts

Everything else belongs to a module. A module defines its own state type and an accessor, and reads another module's part through that module's accessor:

```go
// in Virga's linstor module
type State struct {
	Controller Controller
	Satellites map[string]Satellite
}

func From(c *model.Cluster) *State
```

- IncusOS state per member is the incusos module's part, on the same terms as LINSTOR's, OVN's or yours.
- A module declares the modules whose parts it reads. A binary whose module list misses one of them refuses to start with exit code 2 and names it.
- An accessor panics when its module's part is absent. That only happens when a module reads a part it didn't declare, so the first test finds it.
- A part's type round-trips through JSON without loss.
- The model holds no secrets. An observer leaves out keys, passwords and tokens, and a module's client reads the ones it needs when it connects. The incusos observer never keeps `pool_recovery_keys`.
- A config key is a secret when Incus hides it, as `network.ovn.client_key` and `acme.eab.hmac`, or when the last word of its last dotted segment, split at `_` or `-`, is `key`, `password`, `secret` or `token`. `user.api-key` is left out. `cluster.join_token_expiry` is kept, because a duration isn't a secret.
- A real node's `hardware`, [The topology](2026-12-29-topology-design.md), can hold keys, WireGuard's for one. The CLI and the harness take it out of the topology before they hand it to anything else, so no seed reaches the model, a record or an environment's project. One reaches a layer's key only within the single hash of a package that embeds the topology, [Working with your HCL](2026-12-29-seam-design.md). Only a local command gets the topology with its `hardware`, which `virga incusos media` needs, [The module interface](2026-12-29-module-interface-design.md).

## Observing

A module that has a part implements `module.Observer`, which fills it, [The module interface](2026-12-29-module-interface-design.md). Observers run in the order of what they read: the core first, then each module after the modules it declared. An observer gets the model built so far, which is how linstor finds its controller in `storage.linstor.controller_connection` and ovn its centrals from `network.ovn.northbound_connection`.

A source that doesn't answer isn't an error of the observation. The observer records what it couldn't read at the grain it reads it, a member or a controller, with the reason. A lost node's IncusOS API never answers, and the model of that cluster still has to be whole enough to plan its removal. Checks and gates treat what couldn't be read as not satisfied.

The core reads from every candidate at once, a real cluster's addresses or an environment's nodes, and takes the first that answers as a member of a cluster, cancelling the others. A member that is down costs nothing once another answers, and `Server` has the address of whichever answered first. When none answers as a member, the core waits for every read. A real cluster's first address in order that answered is then a single node, and an environment's nodes are its topology's. A real cluster that has no remote yet is its topology's nodes at their addresses, [Real clusters](2026-12-29-real-clusters-design.md).

A real cluster from none of whose addresses an answer comes back, each name failing to resolve or each connection failing or timing out, is observed from the earlier model: the run's last whole observation, or a resume's recorded model. Its core is the earlier model's nodes at their addresses, with no server and no members, so a power-off can see its last member gone. Such a model never becomes the earlier one, and the cluster keeps the name the earlier model gives it, its certificate's fingerprint, [Operations](2026-12-29-operations-design.md). An address that answers `GET /1.0` with an error fails the observation, and so does a first observation, which has no earlier model.

A real cluster whose members answer `GET /1.0` as clustered and give no list of themselves, as without a quorum, is observed from the earlier model too, each node held to the certificate it has there. `MembersUnread` says why. A first observation, such as `virga status`, fails: `the remote <name> didn't list its members: <address>: <why>`. An environment's model has its nodes without an earlier one, and so has that of a real cluster that has no remote yet, so their first observation doesn't fail.

In an operation only the gates and the steps before anything changed judge a model without the list, and only the operation's first one. Each later observation of the run fails without it, an environment's too, so a wait goes on until the list is there and a step that needs a new model ends with that error, `the cluster didn't list its members`. Why goes to the run's log and not into the error, so a wait's report stays the same and its remedy comes, [Operations](2026-12-29-operations-design.md). Nodes that are in no cluster have no list either, and an operation on them goes on.

The earlier model stands only for its own cluster. When one of the members that answer has another certificate fingerprint than it has, the observation fails: `the remote <name>: <address> answers as the cluster <fingerprint> and not as <fingerprint>, which it was before`. So a resume isn't carried out on another cluster at the same addresses, whose list wasn't read. An earlier model without a server knows no cluster, and the observation then fails as a first one does.

Every read is bounded. The nodes are read in parallel and a node's read gets 30 seconds at most, so a node that accepts a connection and never answers costs its own entry and nothing else, as does one that accepts none, such as a paused machine. The cluster module reads the pools and then the lists of instances and volumes, 30 seconds each, so its part takes a minute at worst. The linstor module's takes 2 minutes and 5 seconds at worst: 30 seconds for the controller's certificates, 5 to pick one of several controllers, 30 for its version and lists, and 60 to look up its name and then its instance, with the sizes of the devices read meanwhile. With one controller on `http` it is a minute and a half. The nodes' and Incus's lists are read beside all of that. The certificate of a node of a formed real cluster that is no member is taken at the TLS handshake, and nothing more is asked of the node there. An observation waits for it 10 seconds at most, 5 for the connection and 5 for the handshake, so a node that accepts the connection and never answers adds nothing to the modules' own reads of it.

**A host that takes a request and never answers is asked once in an observation,** once for its IncusOS API, the paths under `/os`, and once for its Incus. The first read waits out its time. Every request of the same kind after it fails at once, and its reason is `<host> took a request and didn't answer in time, and is not asked again in this observation`, with `a request for <target>` in it when Incus was to pass it on. The core's reads and the modules' share this by host, `?target=` and API, so a member that hangs on what it passes on to one node is still asked for the others.

- **A host is silent** when a request got its connection, TLS handshake included, and its time was up before any answer. A connection or a handshake that fails or times out doesn't count, and neither does a request that was cancelled, as the core cancels the others once a member answered, so a later read tries such a host again.
- **A host that answered once is never silent,** with an error status too, on the API and for the `?target=` it answered. So one container whose SFTP server hangs doesn't keep Virga from the next one, though the requests for both go to the same member, [linstor](2026-12-29-module-linstor-design.md).
- **Incus and the IncusOS API are apart,** since each can hang alone. A member whose IncusOS API hangs still gives the cluster's pools and lists, and a node whose Incus hangs is still read by the `incusos` module.
- **A node whose own IncusOS API is silent has 5 seconds for its Incus's `GET /1.0`** in place of 30, unless its Incus answered before in the observation. Incus answers that request from memory, so one that takes longer most likely hangs as well. A node where both hang costs an observation 35 seconds, or a minute when the core waited for it too, however many modules read it.
- **It lasts for one observation.** The next one asks every host anew, and an operation's requests outside an observation always go out.
- **A request that is spared isn't in the run's log,** since it never went out.

## What a module keeps

Some facts can't be observed. Which instances the last power-off stopped and which it left running as infrastructure, what ran on a member before its reboot, or that a drive held a pool before its node was reinstalled, is known only because Virga did it.

A step can keep such a fact: a small JSON document under its module's name, which replaces what the module kept before. Keeping nil removes it, and so does keeping a nil pointer, slice or map. Each observation loads every module's document once, after the core, and hands each observer its own, so it reaches a plan through the model like everything else. Environments and real clusters keep through one interface, `module.Keeper`, so a module keeps the same way on both.

- **For an environment** it is on the project, `user.virga.kept.<module>`. A layer's manifest holds a copy, and restoring the layer brings it back.
- **For a real cluster** it is a file per module under `<state>/virga/clusters/<fingerprint>/`, local as the records are. Until bootstrap has formed the cluster the directory is named after the remote, [Operations](2026-12-29-operations-design.md).
- **A document that couldn't be saved fails its step at once,** since no observation would bring it back.
- **A gate never rests on it,** because it may be missing. Kept state feeds notes and choices: what a power-on starts, the infrastructure it waits for, what a reboot starts again, a warning about a drive.
- **It holds no secrets,** as the rest of the model. A tool's state, below, may.

## A tool's state

A tool that Virga runs on your code has a state of its own, tofu's for one, [tofu](2026-12-29-module-tofu-design.md). It travels as its module's kept document and is a different kind of thing from a kept fact. A kept fact is small and may be missing. A state is neither.

It is saved gzip then base64, and a layer's manifest copies it as it copies every kept document. Restoring `platform` brings back the state that matches the machines, and restoring `clustered` brings back none. This holds for it:

- **It has an allowance, 64 KiB as stored.** Every command reads the project's config whole, and each layer's manifest holds a copy. An apply whose state is over the allowance fails once tofu has run. The state stays in its file, the document is then `{"file": "<that file>"}`, and the error names the size, the allowance and the path. The next apply starts from the file. A named layer taken then holds the path and not the state, and a later apply of the same run writes that file, so after a restore of the layer an apply starts from what the file holds by then, which can be newer than the machines.
- **The next apply rests on it, so an apply marks itself before tofu runs.** The document is `{"state": ..., "in_flight": "<the state file tofu is writing>"}` from before tofu starts until the state it leaves is kept. It has no `state` when the apply starts from none.
- **tofu never writes the only copy of the state an apply starts from.** An apply that starts from a state over the allowance first writes it to `terraform.tfstate.started`, beside the file tofu writes, and the document has that path as `file` while tofu runs. So a Virga killed at any moment loses no state there was to start from. The copy is removed once another state is kept. One that can't be removed stays, and the apply doesn't fail for it.
- **Only a state is kept,** and a file is one when it holds a JSON object, so one that was cut off isn't. When tofu leaves other content, it is moved to `terraform.tfstate.broken` beside the file and the step fails. When tofu leaves the file empty or gone, the step fails if the apply started from a state. In both cases the state the apply started from is put back into the file and the document stays as marked, and an apply that started from none keeps nothing. A move or a put-back that fails leaves the document as marked too, and the error says so.
- **With no document at all an apply plans from no state,** which is right on a cluster nothing was applied to. Virga doesn't look whether the root's resources exist all the same. Where they do, tofu can only create, and Incus refuses the first one that exists. So the error of every apply that fails after it started from no state ends with one line more: `the apply started from no state. If this cluster holds the root's resources already, their state is lost, and restoring a layer brings back a cluster and a state that match`. Nothing that exists is changed or destroyed on the way.
- **It may hold secrets, an environment's alone,** which the adapter made up for the test. The module's part of the model is empty, so the state reaches no model, record or status, and no gate rests on it.

A document with `in_flight` set was left by an apply that never kept its state. The next one then says which state it starts from. When it fails, its error ends with one line more wherever that state may lack what the cluster holds:

| The document | The apply starts from | It says | The last line of its error |
|---|---|---|---|
| there is none | no state | nothing | the one above, `the apply started from no state` and so on |
| has a `state` or a `file`, and no `in_flight` | that one | nothing | none |
| `in_flight` holds a state | that one, as tofu left it | `an apply never kept its state, so this one starts from what it left in <path>` | `the apply started from what one that was cut short left, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore` |
| `in_flight` is empty or gone, its directory is there, and there is a `state` or a `file` | the `state` or the `file` | `an apply never kept its state and left none in <path>, so this one starts from the state kept before it` | `the apply started from the state kept before one that was cut short, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore` |
| `in_flight` holds anything else, and there is a `state` or a `file` | the `state` or the `file` | `an apply never kept its state and what <path> holds isn't a state, so this one starts from the state kept before it` | the same as in the row above |
| `in_flight` is empty or gone, its directory is there, and there is neither | no state | nothing | the one above, `the apply started from no state` and so on |

What tofu left in `in_flight` lacks what it created after its last write when tofu was killed, or when its output's reader went away, as with a killed Virga. The apply can then fail on Incus's `already exists`, and the way out is to restore a layer.

An apply that can't read the state there was fails before tofu runs, and the document stays as it is. Each of these errors ends with `so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore`:

| The document | The error begins with |
|---|---|
| `in_flight` holds anything else, and there is no `state` and no `file` | `an apply never kept its state and what <path> holds isn't a state` |
| `in_flight` is gone with its directory, whatever else there is | `an apply never kept its state and <path> is gone` |
| the `file` the apply would start from is gone | `tofu's state is over the allowance and <path>, which held it, is gone` |
| the `file` the apply would start from holds anything else | `tofu's state is over the allowance and <path>, which held it, holds none` |

## Recorded models

A model serializes to one JSON document: the core, then each part under its module's name. A recorded model is that document in a file. Checks and decide steps are unit-tested against recorded models, and a recorded model loads only in a binary that has every module the recording names. A part of a loaded module that isn't an observer is passed over. A recording with a field the binary doesn't know is refused with the part named, so a recording that no longer matches its types fails loudly instead of loading with zero values. A field the recording lacks loads as its zero value.

The recorded models committed to Virga's repository come from virtual clusters only. A model of a real cluster holds no secrets, but it still describes someone's infrastructure, and it stays on the machine that recorded it.

## Checks

A check is a Go function of the model that returns an error: `cluster.Healthy`, `linstor.SatelliteOnline("node-2")`, `ovn.RaftComplete`. A check that takes arguments is a function that returns a check. The same check serves four uses:

- `Eventually` in a test, while things settle
- an assertion after a step
- an operation's postcondition
- `virga status` on a real cluster

A check that a module lists for `virga status` is a `model.NamedCheck`. Its `Summary` and `Covers` are the summary and the description of its command, `virga cluster healthy` for one. A column that a module adds to `virga status` has a `Help`, a few words on what its values say. A module whose observation runs commands in instances, as ovn's does, implements `module.ExecDescriber`. Its `Executes` names them, for the help of each command that reads a cluster.
