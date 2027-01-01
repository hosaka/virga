# A Place For Physical Networks Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A topology names each `physical` network with its parent, the import writes that list, and a join answers Incus from it, so a cluster with such a network can be adopted and a node of it replaced.

**Architecture:** The cluster module's section gets a list `networks`. The module reads each network's parent on each member, answers a join from the list behind a gate, and gives the parents to a node's seeds through `module.Seeds`. The engine names a virtual node's interface after that, and `virga incusos media` refuses a real node that lacks the name. The join's clear step also deletes the pools that block a join in the node's own Incus.

**Tech Stack:** Go 1.26.12, Incus 7.8.0's client, incus-osd's API types at the pinned commit. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-28-phase-13-a-node-is-replaced-design.md`, section "Phase 13b: a node of a plain cluster is replaced". The passages it links, in the same directory: `2026-12-29-module-cluster-design.md` ("The networks of the section", the rows of "Its part of the model", and the passage after "The member's own config"), `2026-12-29-installing-incusos-design.md` ("The seeds"), `2026-12-29-layers-design.md`, `2026-12-29-module-incusos-design.md` and `2026-12-29-topology-design.md`. Every refusal's words are in those passages. Copy them from there.

## Global Constraints

- The branch is `phase-13b-design`, which has the design's commit on `main` at `accf4c9`.
- Code is Apache-2.0 compatible. Nothing is copied from GPL, AGPL or LGPL code.
- `just check` and `just test` pass at every commit. `just fmt` fixes what `just check` reports. Read `docs/TESTING.md` before you write or run a test, and `CONTRIBUTING.md` for the commit subjects: `<module>:`, `<package>:`, `cmd/virga:`, `tests:`, `examples:`, `docs:`. A commit covers one package where it can. A generated file, such as a recorded model, never goes in the commit that changes the code.
- A code comment has one line and says what is, never what was. A doc comment on an exported name of `module`, `cluster` or `incusos` is documentation: as long as its reader needs, wrapped at 80 columns, in simple English.
- Docs use commas and full stops, no semicolons. Docs are written with the `/simple-english` skill.
- The designs are written already. A task changes a design only where the code had to differ from it, in a `docs:` commit of its own.
- The only change of the module API is the field `Interfaces` of `module.Seeds`. No new hook, and nothing reads a node's `hardware` beside `virga incusos media`.
- Virga creates no network and deletes no network.
- Every incus command names its remote, `virga:` for test machines.
- Never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. Real output stays out of the repo.
- A run of `just test system` allows no edit of Go code beside it. Make sure that the host has free memory right before a run, as `docs/TESTING.md` asks, and run from a clean tree.
- Only the user makes a release. No tag is created, moved, deleted or pushed.
- The user's own infrastructure repository is never read.

## Review Focus

Each has a test in the task named, and the spec names none of them.

1. **A member that is `Offline` while the import runs.** Its parent is unread, so the import names the network as outside with the reason, and writes no entry from the members that did answer. Task 6, `TestImportLeavesOutANetworkWithAnUnreadParent`.
2. **A pool on the node with the cluster's pool name that an operator uses.** The clear step deletes nothing and stops with the refusal that names the pool and what uses it. Task 5, `TestClearRefusesAPoolInUse`.
3. **A pool on the node that another module answers the join for.** Its deletion can reach the cluster, so the step sends no delete and refuses. Task 5, `TestClearRefusesAPoolOfAnotherModule`. A pool whose name the cluster doesn't have is left, `TestClearLeavesAPoolTheClusterLacks`.
4. **A model that an earlier Virga recorded, without parents or statuses.** The gate treats every parent as unread and every listed `physical` network as one the cluster has, so a resume judges as before. Task 4, `TestNetworksGateOnAModelWithoutParents`.
5. **Two entries with the same parent.** That is one interface name, so a virtual environment builds. Task 2, the second case of `TestClusterSeedsGiveEachParentOnce`.

## The files

| File | What changes |
|---|---|
| `cluster/settings.go` | `NetworkSettings`, `Settings.Networks`, their rules, `Settings.Parents`. |
| `cluster/state.go`, `cluster/module.go`, `cluster/devices.go` | The parents and statuses of the `physical` networks, and the pools of a node that is no member. |
| `cluster/networks.go` (new) | The join's gate, its answer and its notes for networks. |
| `cluster/join.go`, `cluster/bootstrap.go` | The gate and the answer in the join's plan, the wider clear step. |
| `cluster/intake.go`, `cmd/virga/internal/intake/` | The import writes the list. |
| `module/module.go` | `Seeds.Interfaces`. |
| `internal/seed/seed.go` | The interface's name of a virtual node, and the refusal of two names. |
| `internal/layerkey/key.go` | The name in the key of `installed`. |
| `internal/install/install.go`, `internal/env/env.go`, `internal/fault/fault.go` | The name at an install, and the reinstall that refuses another. |
| `internal/seed/real.go` or `incusos/media.go` | The rule on `hardware.network`, beside its neighbours. |
| `topology/reference.yaml`, `examples/*/virga/topology.yaml` | The list. |
| `test/system/cluster/rejoin/`, `test/system/install/node/`, `test/system/adapter/` | The three proofs. |
| `test/models/*.json` | Recorded again where the model changed. |
| `docs/UPSTREAM.md`, `docs/ROADMAP.md` | The facts that were tried, and the stage. |

---

### Task 1: The list in the section

**Files:**
- Modify: `cluster/settings.go`, `topology/reference.yaml`, `docs/ROADMAP.md`
- Test: `cluster/settings_test.go`, `topology/topology_test.go`

**Interfaces:**
- Produces:
  - `type NetworkSettings struct { Name string; Parent string }`, with the tags `json:"name" yaml:"name"` and `json:"parent" yaml:"parent"`.
  - `Settings.Networks []NetworkSettings`, with the tags `json:"networks,omitempty" yaml:"networks,omitempty"`.
  - `func (s Settings) Parents() []string`, the parents of the list, each once, in the order of the list.

- [ ] **Step 1: Write the failing tests** in `cluster/settings_test.go`, as a table in the form of the file's tests of pools.

`TestSettingsReadTheNetworks`: the section `networks: [{name: uplink, parent: br0}, {name: dmz, parent: br0}]` gives those two entries, and `Parents()` is `[]string{"br0"}`. A section without the key gives none.

`TestSettingsRefuseANetwork`, each case through `SettingsOf` and with the error's whole text:

| Section | Error |
|---|---|
| `networks: [{parent: br0}]` | `a network of the cluster section has no name` |
| `networks: [{name: uplink}]` | `network uplink has no parent` |
| two entries named `uplink` | `network uplink is in the cluster section twice` |

- [ ] **Step 2: Run them.** `go test ./cluster -run 'TestSettingsReadTheNetworks|TestSettingsRefuseANetwork'`. Expected: FAIL, `Networks` is not defined.
- [ ] **Step 3: Implement** the type, the field, `Parents` and the rules, which run where `PoolSettings.check` runs. The doc comments say that Virga doesn't create the network, that the parent is one name for all members, and what the parent is on IncusOS, from "The networks of the section".
- [ ] **Step 4: Add the list to `topology/reference.yaml`,** after `pools`, as the schema in `2026-12-29-topology-design.md` has it: `networks:` with `- name: uplink` and `parent: uplink`, and the two comments of that schema. Run `go test ./topology ./cluster`. If a test compares the design's schema with the file, it passes now. Fix each test that counted on a section without networks.
- [ ] **Step 5: Run `just check` and `just test`.** Expected: both pass.
- [ ] **Step 6: Commit** `cluster: Add the physical networks to the section`, then `topology: Add the networks to the reference`. In `docs/ROADMAP.md`, set the status of phase 13 to say that stage 13b is started, and commit `docs: Phase 13b is started`.

### Task 2: The interface's name in a node's seeds

**Files:**
- Modify: `module/module.go:266-311`, `cluster/module.go`, `internal/seed/seed.go`, `internal/layerkey/key.go:313-324`, `internal/install/install.go:255-272`
- Test: `module/module_test.go`, `cluster/module_test.go`, `internal/seed/seed_test.go`, `internal/layerkey/key_test.go`

**Interfaces:**
- Consumes: `Settings.Parents()` of Task 1.
- Produces:
  - `module.Seeds.Interfaces []string`. `module.SeedsOf` has each name once, in the order of the modules.
  - `func (Module) Seeds(t *topology.Topology, node string) module.Seeds` on `cluster.Module`, with the line `var _ module.Seeder = Module{}`.
  - `seed.DefaultInterface = "uplink"`.
  - `func seed.Interface(node string, names []string) (string, error)`: `DefaultInterface` for no name, the name for one, and for more the error `the modules name the interfaces br0 and br1 for node-1, and a virtual node has one interface`, with `cluster.Enumerated`'s form of a list. `internal/seed` must not import `cluster`, so move that helper or write the list there.
  - `seed.Node.Interface string`. If the field is empty, `seed.Files` names the interface `DefaultInterface`. Otherwise it names the interface after the field.

- [ ] **Step 1: Write the failing tests.**
  - `module`: `TestSeedsOfHasEachInterfaceOnce`. Two seeders that give `[]string{"br0"}` and `[]string{"br0", "br1"}` give `[]string{"br0", "br1"}`.
  - `cluster`: `TestClusterSeedsGiveEachParentOnce`. A section with the parents `br0` and `br1` gives both. A second case with two entries of the parent `br0` gives `[]string{"br0"}`. A topology without the section, and one whose section `SettingsOf` refuses, give the zero `module.Seeds`.
  - `seed`: `TestInterfaceOfAVirtualNode` for the three cases of `seed.Interface`, with the error's whole text. `TestFilesNameTheInterface`: `seed.Files` with `Interface: "lan"` writes a `network.yaml` whose one interface has the name `lan`, and without the field `uplink`.
  - `layerkey`: `TestInstalledIsKeyedByTheInterface`, beside `TestInstalledIsKeyedByTheModulesApplications` and in its form. The key of `installed` differs between a module that names `lan` and one that names nothing. It is the same for a module that names `uplink` and one that names nothing. `TestInstalledRefusesTwoInterfaces`: two names give the error of `seed.Interface`, and no key.
- [ ] **Step 2: Run them.** `go test ./module ./cluster ./internal/seed ./internal/layerkey`. Expected: FAIL to compile, `Interfaces` is not defined.
- [ ] **Step 3: Implement `Seeds.Interfaces` and `SeedsOf`.** The field's doc comment says what the design's "The seeds" says for each kind of node: a virtual node has one interface and it takes the name, and a real node must have each name as an interface, a bond or a VLAN in its `hardware.network`.
- [ ] **Step 4: Implement the cluster module's `Seeds`,** `seed.Interface` and `seed.Node.Interface`.
- [ ] **Step 5: Key `installed` by the name.** In `data` for `layer.Installed`, keep the input `the modules' applications` as it is. If a node's name isn't `seed.DefaultInterface`, add the input `the interface`, hashed from the name of each node. So a topology without another name keeps its key. Return the error of `seed.Interface`.
- [ ] **Step 6: Pass the name to the install.** `seeds` in `internal/install/install.go` sets `Interface` from `seed.Interface(node, module.SeedsOf(modules, e.Topology, node).Interfaces)`.
- [ ] **Step 7: Find what assumes `uplink`.** `grep -rn '"uplink"' --include='*.go' .` outside tests. Each place that means the virtual node's interface takes `seed.DefaultInterface` or the name from the seeds. A place that means a network's name stays.
- [ ] **Step 8: Run `just check` and `just test`.** Expected: both pass.
- [ ] **Step 9: Commit** by package: `module: Let a module name a node's interfaces`, `seed: Name a virtual node's interface`, `layerkey: Key installed by the interface's name`, `install: Install a node with the modules' interface`, `cluster: Give the networks' parents to a node's seeds`.

### Task 3: The reinstall under another name, and the rule of the media

**Files:**
- Modify: `internal/env/env.go:71-79` and where `keyRelease` is read and written, `internal/install/install.go`, `internal/fault/fault.go:59`, `internal/seed/real.go` or `incusos/media.go`, whichever has the refusals of `hardware`
- Test: `internal/env/env_test.go`, `internal/fault/fault_test.go`, the test file beside the media's other refusals

**Interfaces:**
- Consumes: `seed.Interface`, `seed.DefaultInterface`, `module.Seeds.Interfaces` of Task 2.
- Produces: the key `user.virga.interface` of an environment, `Env.Interface string` and `func (e *Env) SetInterface(name string) error`, in the form of `Release` and `SetRelease`. An environment without the key has `seed.DefaultInterface`.

- [ ] **Step 1: Write the failing tests.**
  - `env`: `TestEnvKeepsTheInterface`, in the form of the test of the release's key. An environment that was loaded without the key has `uplink`.
  - `fault`: `TestReinstallRefusesAnotherInterface`. An environment with `Interface: "uplink"` and modules that name `lan` refuses before it touches a machine: `node-1 would be installed with the interface lan, and the environment's nodes have uplink. Build the environment again`.
  - media: `TestMediaRefusesANodeWithoutTheInterface`. With `Seeds.Interfaces` of `[]string{"br0"}`: a `hardware.network` whose interfaces, bonds and VLANs are named otherwise is refused with `node-3: hardware.network has no interface, bond or VLAN named br0, which a module's section of the topology names, such as the parent of a network in the cluster section`. One case each passes for an interface, a bond and a VLAN named `br0`, and one for a node without `hardware.network`. A WireGuard tunnel or a loopback named `br0` is refused.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Implement the key.** The build of `installed` sets it once every node is installed. `fault.Reinstall` compares it before the install.
- [ ] **Step 4: Implement the media's rule** beside the refusal of a node without `hardware.install`, with the same exit code as its neighbours.
- [ ] **Step 5: Run `just check` and `just test`.** Expected: both pass.
- [ ] **Step 6: Commit** `env: Keep the interface's name of an environment`, `fault: Refuse a reinstall under another interface`, and `incusos: Refuse media for a node that lacks a module's interface` or `seed:` by the package that has the rule.

### Task 4: The parents in the model, the gate and the answer

**Files:**
- Create: `cluster/networks.go`, `cluster/networks_test.go`
- Modify: `cluster/state.go:94-107`, `cluster/devices.go:18-23`, `cluster/module.go:520-546` and where the observation calls `readNetworks`, `cluster/join.go:205-262` and `:476-496`, `cluster/bootstrap.go:177`
- Test: `cluster/module_test.go`, `cluster/join_test.go`, `cluster/bootstrap_test.go`

**Interfaces:**
- Consumes: `Settings.Networks` of Task 1.
- Produces, in `cluster.State`:
  - `NetworkStatuses map[string]string`, tag `json:"network_statuses,omitempty"`: each `physical` network's status for the cluster.
  - `PhysicalParents map[string]map[string]string`, tag `json:"physical_parents,omitempty"`: network, then member, then parent.
  - `ParentsUnread map[string]map[string]string`, tag `json:"parents_unread,omitempty"`: network, then member, then why the parent wasn't read.
- Produces, in `cluster/networks.go`:
  - `func parentKey(network, parent string) api.ClusterMemberConfigKey`, with `Entity: "network"` and `Key: "parent"`.
  - `func networksGate(s Settings, byModule []api.ClusterMemberConfigKey) model.Check`.
  - `func networkAnswers(c *model.Cluster, s Settings) []api.ClusterMemberConfigKey`.
  - `func pendingNetwork(network, status, node string) string`.

- [ ] **Step 1: Write the failing tests of the observation** in `cluster/module_test.go`, beside `TestObserveReadsThePhysicalNetworks` and with its fake server.

`TestObserveReadsTheParents`: the networks `uplink` and `dmz` on two members. `GET /1.0/networks/uplink?target=node-1` gives the parent `br0`, and the read of `dmz` on `node-2` fails. `PhysicalParents` is `{"uplink": {"node-1": "br0", "node-2": "br0"}, "dmz": {"node-1": "br1"}}`, `ParentsUnread["dmz"]["node-2"]` has the reason, `NetworkStatuses` has both networks, and the observation returns no error.

- [ ] **Step 2: Write the failing tests of the gate and the answer** in `cluster/networks_test.go`. The section lists `uplink` with the parent `br0` in each.

`TestNetworksGate`, a table with the error's whole text, from the table of the gate `networks of the cluster` in the cluster module's design:

| The model | Result |
|---|---|
| `uplink` is `Created`, and every member has `br0` | passes |
| `dmz` is `Created` and the section lacks it | `the cluster has the physical network dmz, and the cluster section of the topology doesn't list it. Add the network to the section, with its parent` |
| `node-2` is `Online` and has `bond0` for `uplink` | `network uplink has the parent bond0 on node-2, and the topology gives it br0. A parent that differs by node can't be described` |
| `node-2` is `Offline` and has `bond0` | passes |
| the parent on `node-2` is unread | passes |
| `NetworksUnread` is set | `the cluster's networks weren't read: <why>` |
| `dmz` is `Pending` and the section lacks it | passes |
| the section lists `lan`, which the cluster lacks | passes |
| a module's key answers for `dmz`, which the section lacks | passes |
| a module's key answers for `uplink`, which the section lists | `network uplink is in the cluster section of the topology, and a module answers the join for it. Take it out of the section` |

`TestNetworksGateOnAModelWithoutParents`: a state with `PhysicalNetworks` alone, as an earlier Virga recorded it. A listed network passes, and one that the section lacks is refused.

`TestNetworkAnswers`: an answer for each network of the section that is `Created`, in the order of the section, and none for one that is `Pending`, `Errored` or absent. A network without a status in the model counts as `Created`.

- [ ] **Step 3: Write the failing tests of the plan** in `cluster/join_test.go` and `cluster/bootstrap_test.go`, in the form of the tests of the pools' answers.
  - `TestJoinAnswersForTheNetworks`: the join's request has the key `{Entity: "network", Name: "uplink", Key: "parent", Value: "br0"}` after the three kinds of pool answers.
  - `TestJoinNotesANetworkThatIsNotCreated`: the plan has the note `network dmz is Pending for the cluster, so node-3 doesn't get it. Somebody must define dmz on node-3 before the network is created`, and the same with `Errored`.
  - `TestJoinHasTheNetworksGate`: the plan has the gate `networks of the cluster`, after `sources of the pools outside the topology`.
  - `TestBootstrapJoinsAnswerForNoNetwork`: no join of a bootstrap has a key with the entity `network`, and the bootstrap has no such gate.
- [ ] **Step 4: Run them.** `go test ./cluster`. Expected: FAIL to compile.
- [ ] **Step 5: Implement the observation.** `readNetworks` keeps each `physical` network's status. For each such network and each member that Incus lists, read `srv.UseTarget(member).GetNetwork(name)` and take `Config["parent"]`, side by side, inside the time that the networks' read has. A failed read goes to `ParentsUnread` with `module.WhyUnread`. The doc comments of the three fields say what a model of an earlier Virga lacks.
- [ ] **Step 6: Implement `cluster/networks.go`,** and use it in `planJoin`: the gate after the pools' gates, the notes beside the notes of pending pools, and the answers last in `memberConfig`. The gate gets the modules' keys from `modulesConfig`, as `outsidePools` does.
- [ ] **Step 7: Run `just check` and `just test`.** Expected: both pass. A recorded model under `test/models` that a test reads still decodes.
- [ ] **Step 8: Commit** `cluster: Read the parent of each physical network`, then `cluster: Answer a join for the networks of the section`.

### Task 5: The clear step deletes the pools in the join's way

**Files:**
- Modify: `cluster/state.go`, `cluster/module.go`, `cluster/join.go:247-262` and `:346-392`
- Test: `cluster/module_test.go`, `cluster/join_test.go`

**Interfaces:**
- Produces:
  - `type OwnPool struct { Name string; UsedBy []string }`, with the tags `json:"name"` and `json:"used_by,omitempty"`.
  - `State.OwnPools map[string][]OwnPool`, tag `json:"own_pools,omitempty"`: by node, the pools in the own Incus of a node that answers and is no member of a cluster, sorted by name.
  - `clearStep(c *model.Cluster, node string, members []string, own []string, byModule map[string]string) plan.Step`. `own` are the names of the pools that the cluster module itself answers the join for: the pools of the section that the cluster has, and the pools outside it from `outsidePools`. `byModule` has, by pool, the name of the other module that answers for it.
  - `modulesConfig` also returns which module gave each key, so that `byModule` can name it.

- [ ] **Step 1: Write the failing tests.**
  - `TestObserveReadsTheOwnPoolsOfANodeThatIsNoMember`: a node whose Incus isn't clustered and has the pool `data` gives `OwnPools["node-3"]`. A member gives none. A node that doesn't answer gives none and no error.
  - `TestClearDeletesAPoolOfTheClustersName`: the node's Incus has `data`, unused, and the cluster has `data`. The step deletes it with `DELETE /1.0/storage-pools/data` on the node's own Incus and says `deleted the pool data in node-3's own Incus`.
  - `TestClearLeavesAPoolTheClusterLacks`: the node's Incus has `scratch`, unused. The step sends no delete.
  - `TestClearRefusesAPoolInUse`: `data` has `used_by` with one instance and two volumes. The step sends no delete and ends with a final error: `node-3's own Incus has the pool data, which the instance web and 2 volumes use. The join can't create the cluster's pool data over it. Delete them on node-3, or install the node again`.
  - `TestClearRefusesAPoolOfAnotherModule`: the node's Incus has `linstor`, unused, and `byModule` has `linstor` for it. The step sends no delete, for that pool or for any other, and ends with a final error: `node-3's own Incus has the pool linstor, which the linstor module answers the join for. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again`. A second case has the same pool in `own` too, and is refused the same way.
  - `TestClearSkipsTheNodesPoolsOfAMember`: when the node is a member already, the step reads no pool on it, as it deletes no certificate.
  - `TestClearNamesThePoolsThatTheModelHas`: with `OwnPools["node-3"]` of `data`, the step's `Say` ends with `and the pool data in node-3's own Incus, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pool`. Without them it has the general line: `and each unused pool in node-3's own Incus that the cluster module answers the join for`.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Implement the observation of `OwnPools`,** where the module reads a node's own Incus for the gate `node <node> can join`.
- [ ] **Step 4: Widen the step.** After the certificates, reach the node's own Incus as `joinStep` does, with `reach(ctx, a.To(c, node), []string{address})`, list its pools, and judge each by name and `UsedBy`. The step reads the pools itself and never deletes by the model. Rename the step to `clear what an earlier join left of <node>`, since it is no longer about the certificate alone. Run the test that covers resumed records. If a record with the old name no longer resumes, keep the old name.
- [ ] **Step 5: Pass the two lists** from `planJoin` and from the bootstrap's joins. A bootstrap passes the names of the pools that it creates as `own`. A module answers for a pool when one of its keys has the entity `storage-pool`, the pool's name and the key `source`, as `outsidePools` judges it. The step judges every pool before it deletes one, so a refusal leaves the node as it was.
- [ ] **Step 6: Run `just check` and `just test`.** Expected: both pass.
- [ ] **Step 7: Commit** `cluster: Read the own pools of a node that is no member`, then `cluster: Delete the pools that block a join on the node`.

### Task 6: The import writes the list

**Files:**
- Modify: `cluster/intake.go:58-92`, `cmd/virga/internal/intake/intake.go:54` and `:250-253`, `cmd/virga/internal/intake/output.go:125-153`
- Test: `cluster/intake_test.go`, `cmd/virga/internal/intake/intake_test.go`, `cmd/virga/import_test.go`

**Interfaces:**
- Consumes: `State.PhysicalParents`, `State.ParentsUnread` of Task 4, `NetworkSettings` of Task 1.
- Produces:
  - `Imported.Settings.Networks` has an entry for each `physical` network whose parent was read on every member and is the same on all, sorted by name.
  - `type LeftOutNetwork struct { Name string; Parents map[string]string; Unread map[string]string }` and `Imported.LeftOutNetworks []LeftOutNetwork`, in the form of `LeftOutPool`.

- [ ] **Step 1: Write the failing tests.**
  - `TestImportWritesTheNetworks`: `uplink` with `br0` on three members gives the entry, and no left-out network.
  - `TestImportLeavesOutANetworkWhoseParentsDiffer`: `br0` on `node-1` and `node-2`, `bond0` on `node-3`. No entry, and the output has `the topology has no place for the physical network uplink, whose parent is br0 on node-1 and node-2 and bond0 on node-3. Virga refuses a join to the cluster, and a virtual copy lacks the network`.
  - `TestImportLeavesOutANetworkWithAnUnreadParent`: `node-3` is unread. No entry, and the line says `br0 on node-1 and node-2 and not read on node-3: <why>`.
  - In `cmd/virga/import_test.go`, the fake at line 95 serves the network `uplink` with a parent on each member. The written topology has the list, and the line at line 285 is gone.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Implement.** `Outside[""]` and its two lines in `outsideLines` go, and the left-out networks get the new line. The topology that the import writes must pass `SettingsOf`.
- [ ] **Step 4: Run `just check` and `just test`.** Expected: both pass.
- [ ] **Step 5: Commit** `cluster: Import the physical networks`, then `cmd/virga: Write the networks that the import read`.

### Task 7: The examples and the proofs on virtual nodes

**Files:**
- Modify: `examples/cluster-basic/virga/topology.yaml`, `examples/cluster-linstor/virga/topology.yaml`, `examples/cluster-ovn/virga/topology.yaml`, `test/system/cluster/rejoin/rejoin_test.go`, `test/system/adapter/intake_test.go:150-165`, `docs/UPSTREAM.md`
- Create: a test in `test/system/install/node/`
- Regenerate: `test/models/*.json`

**Interfaces:**
- Consumes: everything above.

- [ ] **Step 1: Add the list to the three examples' topologies,** `networks` with the name `uplink` and the parent `uplink`, in the key order that the files have. Commit `examples: Name the physical network in the topologies`.
- [ ] **Step 2: Write `TestInstallNamesTheInterface`** in `test/system/install/node/`, in the form of the package's test of one node. Its topology has one node and the list `[{name: lan, parent: lan}]`. After the install:
  - The node's IncusOS network state has a bridge `lan`, and no device `uplink`.
  - `CreateNetwork` of a `physical` network `lan` with the parent `lan` on the node's own Incus succeeds, and the test deletes it.
- [ ] **Step 3: Widen `TestClusterRemoveAndRejoin`.** It keeps the reference topology, which has the list since Task 1.
  - A step `network` after `probe` creates the `physical` network `uplink` with the parent `uplink` on each member with a target and then for the cluster, as `createNetwork` in `test/system/ovn/bring_test.go:268-275` does.
  - A step `leftover` after `reinstall` sends a join request of the test's own for `node-1`, with the token of the cluster and the pool's source but without the answer for the network. It must fail with an error that has `option "parent": Required value`. Then the node's own Incus has the pool `data`.
  - `rejoin` stays as it is. The join's output must have `deleted the pool data in node-1's own Incus`.
  - A step after `rejoin` makes sure that the network `uplink` is `Created` on `node-1` with the parent `uplink`.
- [ ] **Step 4: Widen the import's system test** in `test/system/adapter/intake_test.go`. Its cluster gets the `physical` network `uplink` before `virga init` runs. The written topology has the list, and the output has no line on a `physical` network.
- [ ] **Step 5: Make sure that the host has free memory, then run** `just test system install cluster adapter -run 'TestInstallNamesTheInterface|TestClusterRemoveAndRejoin|TestAdapter'`, with the name of the import's test as the file has it. Expected: PASS. Then `just test example cluster-basic`. Expected: PASS.
- [ ] **Step 6: Try the facts that the design leaves open,** on the kept environment of the rejoin test, with incus commands that name the remote `virga:`. Write each answer as a row of `docs/UPSTREAM.md` among the rows that a check covers, and name `TestClusterRemoveAndRejoin` as the check.
  - What the deletion of the node's own pool does to the volume in `local` under it, and whether the storage step makes it again. The same for a pool that IncusOS made of the node's drives: whether `zpool destroy` ran, and what `GET /1.0/system/storage` of the node says of the pool afterwards. The rejoin test has the second form. If the reference topology gives no node the first form, try it once by hand on a node with `in_local`, and say in the row that no test repeats it.
  - A network that the failed join left on the node: after the test's own request, whether the node's own Incus has a network `uplink`. Then once with the list's parent and once with another, whether a later join goes through.
  - If a left network with another parent blocks a join after a failed join of Virga's own, stop and report it. The design then widens the clear step, and that is the user's decision. A block after the test's own request alone changes nothing.
- [ ] **Step 7: Record the models again,** with the two commands of `docs/TESTING.md` under "Running them" that set `VIRGA_RECORD`, for each model whose state changed. Make sure that `git diff --stat test/models` shows only the new fields and what a fresh run always changes.
- [ ] **Step 8: Run `just check` and `just test`.** Expected: both pass.
- [ ] **Step 9: Commit** `tests: Prove a renamed interface on a virtual node`, `tests: Rejoin a node to a cluster with a physical network`, `tests: Import a cluster with a physical network`, `tests: Record the models again`, and `docs: Add what a join leaves on a node` for the rows.

### Task 8: The pull request, and a stop

**Files:**
- Modify: `docs/ROADMAP.md`, and a design only where the code had to differ from it

- [ ] **Step 1: Read the 13b section and its passages against the code.** Correct each sentence that the code made false, in a `docs:` commit. Don't set the stage to built in `docs/ROADMAP.md`. It stays started until the two runs below are done.
- [ ] **Step 2: Run `just check` and `just test` on the branch's last commit.** Expected: both pass.
- [ ] **Step 3: Push** with `git push -u origin phase-13b-design`.
- [ ] **Step 4: Open the pull request** on the forge. Its title says what the change does, without a phase's label: `Give physical networks a place in the topology, and join a node to a cluster that has them`. Its description has no date, links the forge's runs at `code.hosaka.cc`, and has a section `Open before the merge` with these two items, which the user runs from the branch against a real cluster that has a `physical` network:
  - A read-only import, `virga init --cluster <remote>`: the topology that it writes has the list with the parent, or the line that names each member's parent.
  - `virga status --cluster <remote>`: the observation reads each parent, and a member that doesn't answer is unread and no error.
- [ ] **Step 5: Stop.** Don't merge, and don't run either command. Report the pull request's link and the two open items.
