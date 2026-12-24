# Phase 9b: LINSTOR Bootstraps, Proven on cluster-linstor, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A cluster with LINSTOR storage bootstraps and takes a joining node: the linstor module's observer, checks and seed, its parts in bootstrap and join, and the hook through which a repository's own module brings the controller by applying its tofu code in the middle of bootstrap, proven by `examples/cluster-linstor`.

**Architecture:** A module `linstor` reads the controller through LINSTOR's REST API with golinstor and each member's satellite through the IncusOS API. Its part in bootstrap makes the founder's storage and satellite, calls a hook of its own for the controller, registers the founder and creates the Incus pool, and its part in join does the same for the node before the join. `examples/cluster-linstor` answers the hook with a module of its own, `controller`, which applies the controller's instance with `tofu.Entries`, installs `linstor-controller` at the satellites' version through the Incus exec API, and applies the server's connection.

**Tech Stack:** Go 1.26.12, `github.com/LINBIT/golinstor` v0.66.0 (new, Apache-2.0), the packages 9a added, the image `images:debian/13/cloud`, the package repository `packages.linbit.com/public`, suite `trixie`.

**Spec:** `docs/SPEC.md` section 14 "Phase 9b" as 9a's Task 1 wrote it, and sections 6.4, 5.4 "The seeds", 6.2 "`virga incusos media <node>`", 6.3 "`virga cluster bootstrap`" and "`virga cluster join <node>`", 7.2 "Before the cluster has a remote", 7.3. Where this plan and SPEC.md disagree, stop and say so.

**This plan was written before 9a was built.** Task 1 held it against 9a as merged at `e9a43d5`, and the names, paths and signatures below are the code's there. Upstream facts below were read in source, at incus-os `464517a4`, Incus 7.8.0, linstor-server 1.36.0 and the provider's v1.2.1. Task 3 sees them on a node before any step is written on them.

Three the user confirmed from a production cluster, so Task 3 can expect them: a volume whose `use` is `linstor` works on an IncusOS pool that isn't named `local`. Incus never registers a satellite, so the node has to be created in LINSTOR, and its satellite has to be online before a join. LINBIT's `trixie` `misc` lists the same `linstor-controller` versions as the section IncusOS builds from, 1.31.3 to 1.36.0 at the time of writing.

## Global Constraints

- Work on the branch `linstor-bootstraps`, from `main` once 9a is merged, never on `main`.
- The engine imports no module. `linstor` joins the modules' pattern of `test/lint/engine-imports-no-module.sh`, which names it already. `module`, `install`, `seed`, `op`, `plan` and `runtime` are engine code.
- **Nothing of this stage is run against a real cluster.** The two fixes for real nodes, Tasks 9 and 10, are proven on fakes alone. Name the remote in every incus command, `virga:` for test machines.
- **The user's own repository is closed.** Nothing here reads it or is designed for it.
- **The example pins no LINSTOR version.** The controller's version is read from the members' satellites, whatever the release under test carries.
- **Out of scope:** OVN, apps, linstor's parts in update, reboot, poweroff and poweron, its controller as infrastructure, more examples.
- The examples stay out of `just system` and out of both workflows.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values: the application is `incus-linstor`. The satellite listens on 3366, the controller's REST API on 3370. A member's storage for LINSTOR is the IncusOS pool `linstor` on its LINSTOR drives, with the volume `linstor` whose `use` is `linstor`, and the LINSTOR storage pool on it is `linstor`, on the dataset `linstor/linstor`. Its kind is `zfsthin`, `ZFS_THIN` in the REST API, since a thick `zfs` pool refuses a volume of Incus's default size on a 4 GiB drive, decision 17. The example's Incus pool is `remote`. The controller's instance is `linstor-controller` in the project `default`, at host `.101` of the environment's subnet.
- The model holds no secrets. The observer copies no LINSTOR property as such. It reads the values it needs from exact keys, and the names of snapshots from the keys that begin with `Aux/Incus/snapshot-name/`. A snapshot's name is the user's own word and is kept whatever it ends in. Section 5.5's rule for config keys, `model.Secret`, isn't asked about LINSTOR's keys: it would hide a snapshot named `token` and miss `NetCom/SslConnector/KeyPasswd`.
- Commits follow `CONTRIBUTING.md`. `linstor: ...` for the module, `examples: ...` for an example's HCL and adapter.
- Run `just fmt` before `just check`. Keep Bash output small.

## Decisions this plan makes

1. **cluster-linstor copies cluster-basic's files, it doesn't build on them.** Each example is a complete repository a user can copy out, so nothing is shared by reference. `versions.tf`, `.gitignore` and `.terraform.lock.hcl` are the same in both, and a test in `adapter` holds them byte for byte equal.
2. **The topology has two drives per node,** `data` for the local pool and `linstor` for LINSTOR, and a `linstor` section: the Incus pool's name, the drives, a layout for more than one, the members that are diskless, and the place count.
3. **The controller's version comes from the model, and is the staged one.** IncusOS fills an application's `friendly_version` by running `/usr/share/linstor-server/bin/Satellite --version`, `incus-osd/internal/applications/app_incus_services.go`, so for `incus-linstor` it is `<the satellite the next start runs> [<image version>]`. The incusos module reads it already, and the linstor observer takes the text before the first space as the member's staged version. On a node that hasn't staged an update since it booted, that is the version it runs too, which is every node at bootstrap and a node that joins.
4. **The package is installed by the example's module, not by tofu.** tofu makes the instance with its address. The module runs a script in it through the Incus exec API, which adds LINBIT's repository and installs the `linstor-controller` whose version starts with the satellites'. The version then never enters the tofu code, and phase 10's upgrade hook can run the same script.
5. **Three steps answer the controller's hook:** `tofu apply -target=incus_instance.linstor_controller`, the install, and `tofu apply -target=incus_server.linstor`. The server's connection is a step of its own because Incus asks the controller for its version when the key is set, and reverts the key when nothing answers.
6. **The controller runs on the founder,** since it comes before the joins and the pool has to exist for a join. The example's module checks the staged placement against the founder in a step of its own, and fails with both names and the two ways out, `--founder` or the placement file.
7. **The controller's NIC is a `bridged` device on `uplink`,** not on a network of the cluster. The controller is made before the other nodes join. A cluster of one member does make a `physical` network, as Task 3 saw, but each later join then has to answer for the network's member key `parent`, as it answers for a pool's `source`. A join that doesn't fails with `Invalid value for network "uplink" option "parent": Required value`. It leaves the node's `data` pool in the node's own Incus, so every retry fails with `Config key "source" is cluster member specific`. SPEC.md words the reason so.
8. **The controller's address is static,** given through `cloud-init.network-config`, at host `.101` of the subnet. Nodes are static from `.11` and the bridge's leases start at `.129`, section 8.1, so `.101` to `.128` are the adapter's to give. SPEC 8.1 says so from this stage.
9. **When the outside repository can't be reached** the install step fails, final, with apt's last lines and the host it asked. The bootstrap stops there with the cluster formed, and `virga operation resume <id>` runs the step again. In a layer's build the build fails, no `clustered` snapshot is taken, and the next run builds from `installed`. A repository that answers and lacks the version fails the same step with `packages.linbit.com has no linstor-controller <version>`. Nothing installs another version in its place.
10. **Where no module answers the hook,** linstor's wait for the controller is all the plan has there. It holds when `storage.linstor.controller_connection` names a controller that answers, and otherwise fails after its 5 minutes and says to set the key and resume.
11. **A module takes part in an operation through another module's hook.** `op.Through` lets linstor say that a module answering its controller hook takes part in bootstrap, so the example's module is named in the help and its code is in `clustered`'s key.
12. **A joining member's pool config comes from a hook,** `cluster.MemberConfigurer`, since the join step answers Incus for the topology's local pools alone today.
13. **cluster-linstor declares no `platform` layer in this stage.** A power-off and power-on of a cluster whose volumes are on LINSTOR wait for phase 10's parts. Its scenario starts from `clustered`, where LINSTOR holds no volume yet, and applies from there.
14. **A node that isn't a member is trusted by its fingerprint.** A join on a real cluster reads the node at its topology address without verifying it, names the certificate's SHA-256 in the plan as a note, which is listed before the confirmation, and pins that certificate for every request the run sends the node. A resume pins the recorded one. This settles section 14's question.
15. **`virga incusos media` takes `--remote <name>`** and puts that remote's client certificate into the image. Without it the client's own goes in, as today.
16. **A satellite's running version comes from LINSTOR, its staged one from IncusOS.** The controller refuses a satellite of another version, so a satellite that is `ONLINE` runs the controller's and one that is `VERSION_MISMATCH` runs another. `StagedMatchesController(member)` compares decision 3's staged version with the controller's, and is delivered here. Task 3 saw on a node that `friendly_version` changes when an update is staged and before the reboot.
17. **The LINSTOR storage pool's kind is `zfsthin`,** `ZFS_THIN` in the REST API. A thick `zfs` pool reserves a volume's whole size, and in Task 3 it refused a volume of Incus's default size on a 4 GiB drive: `Unable to deploy resource: Message: 'Not enough available nodes'`, with `the storage pools have to have at least '10485760' free space`. The same volume was made on `zfsthin`, which a production cluster of this layout uses too. Section 6.4 says why.

## Review Focus

- **A resume after the install failed halfway.** apt leaves a half-configured package. The script is safe to run twice, and the step has no `Done`, so the record decides: a resume runs a failed install again and skips one that finished. Test in Task 11.
- **`--founder node-2` with the placement naming node-1.** The check's step fails with both names before tofu runs. Test in Task 11.
- **The controller answers at another version than the members have staged,** as after a restore onto a newer release. The wait fails at once and names both versions, since waiting changes nothing. Test in Task 7.
- **A satellite that is `ONLINE` on a node whose LINSTOR storage pool is missing,** as after a join that failed between the two steps. The storage pool's step has its own `Done`, so a resume makes it. Test in Task 8.
- **A node reinstalled under its old name is still registered in LINSTOR.** Registering is done when LINSTOR lists the node at the node's address, and a node listed at another address fails the step and names `virga cluster remove`. Test in Task 8.
- **LINSTOR's REST API answers slowly or not at all** while the controller's member reboots. Every read has the module's 30 seconds and leaves the part unread with the reason, never an error of the observation. Test in Task 5.

## What 9a left under this phase

Section 14 "Phase 9b" lists what 9a's reviews put off, under "The second example meets what was written with one in mind". This stage's proof is `just example cluster-linstor`, with `just check`, `just test` and `just example all` passing. The table says which of those findings that proof depends on. The rest can move to a later phase's Delivers if the stage runs long, and Task 12 moves each one it leaves.

| Finding, by its title in section 14 | The proof depends on it | Where |
|---|---|---|
| `just example` runs an example of any shape | yes: the driver's steps expect four layers with `platform` last, and cluster-linstor has no `platform` | Task 11 Step 3 |
| The test that holds an example to what `virga init` writes takes a module with dependencies of its own | yes: golinstor and what it needs become `// indirect` lines of the example's `go.mod` once `linstor` imports it, and `lxc/incus` or `hcl` a direct requirement where `virga/controller` imports it. What else that test misses can move | Task 5, Task 11 Step 2 |
| `examples/cluster-linstor`'s README says how to use a copy | yes, it is part of the example | Task 11 Step 2 |
| A layer that bootstraps and applies in one build waits until every member reaches the others | not by what Task 3 saw: four joins, 57 s or more apart, never met `Target cluster member is unavailable`, so Task 7 has no wait for it. A bootstrap's joins come right after each other, which Task 11's runs show. If one meets it, yes, and the wait goes into the bootstrap's entries | Task 11 Step 3 |
| Two applies with the same targets fit in one plan | no: the bootstrap's two applies have different targets | can move |
| A module declared in the adapter's `main` package can build a layer | no: the example's module is the package `virga/controller` | can move |
| A root that needs a provider the seam manifest doesn't name is refused | no, but it stays: the user decided that its delivery is this stage's | Task 10a |
| What phase 9a's reviews left in `seam` | no, none of them | can move |
| What they left in `runtime` | no, none of them | can move |
| What they left in `tofu` | no, none of them | can move |
| What they left in the unit tests | no, none of them | can move |
| What they left in the driver of `just example` | no, none of them | can move |

---

### Task 1: Hold this plan against 9a as merged

- [ ] **Step 1:** Read `seam`, `tofu` and `plan.Action` on `main`. Where a name or a signature this plan uses differs, `tofu.Entries`, `ApplyArgs.Targets`, `seam.User`, `seam.Facts`, `seam.Values`, `Action.Workspace`, change the plan, not the code, and say what changed in the first commit's message.
- [ ] **Step 2:** Read section 14 "Phase 9a"'s Settles for what cluster-basic found about the network's name and the provider, and carry it into Task 11's HCL.
- [ ] **Step 3:** Tell the user how long `just example cluster-basic` took and what that makes likely for `cluster-linstor`, before Task 2.
- [ ] **Step 4:** Hold the table "What 9a left under this phase" against section 14 "Phase 9b" as merged. A finding that 9a's last reviews fixed is gone from both, and one they added gets a row.

### Task 2: A module's part in the seeds

**Files:**
- Modify: `module/module.go`, `install/install.go`, `seed/real.go`, `incusos/media.go`, `op/op.go` (`LocalInput`), `cli/operation.go` (`localCommand`, which fills it), `runtime/layers.go` (`installNodes`), `cli/shell.go` (`envReinstall`), `harness/harness.go` (`c.Reinstall`), `layer/key.go` (`Layer.data`) and `docs/SPEC.md` 5.7
- Test: `module/module_test.go`, `install/install_test.go`, `seed/real_test.go`, `incusos/media_test.go`, `layer/key_test.go`

**Interfaces:**
- Produces:

```go
// package module
// Seeds is a module's part in one node's seeds.
type Seeds struct{ Applications []string }

// Seeder is a module with a part in a node's seeds.
type Seeder interface {
	Seeds(t *topology.Topology, node string) Seeds
}

// SeedsOf is every module's part for node, each application once, in module order.
func SeedsOf(modules []Module, t *topology.Topology, node string) Seeds

// package install
Options.Modules []module.Module

// package op
LocalInput.Seeds func(node string) module.Seeds

// package seed
func Real(t *topology.Topology, node, clientCertificate string, more module.Seeds) (map[string][]byte, error)
```

- [ ] **Step 1: Write the failing tests.**
  - `module`, `TestSeedsOf`: two modules that both add `incus-linstor` and one that adds another give each once.
  - `install`, `TestSeedsTakeTheModulesApplications`: with a module that adds `incus-linstor`, the node's `applications` seed lists `incus` then `incus-linstor`.
  - `seed`, `TestRealSeedsTakeAModulesApplication`: the image's `applications` seed has it, once, when `hardware.applications` names it too.
  - `seed`, `TestRealSeedsRefuseASecondPrimaryApplication`: a node whose `hardware.applications` names `operations-center` or `migration-manager` is refused, and the error names the application and says an image has one primary application, Incus. Take the list of primary applications from incus-os's `doc/reference/applications/` and name the commit in the test.
  - `incusos`, `TestMediaCommand` gains both cases: the module's application in the image, and exit code 2 for the second primary one.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3: Implement.** `runtime.installNodes` and the two reinstalls, `virga env reinstall`'s and the harness's, pass the run's modules in `install.Options`. `install.attachMedia` gives `seed.Node` the application `incus` alone today. The CLI fills `LocalInput.Seeds` from `module.SeedsOf`, and `incusos.MediaOptions` carries the node's to `seed.Real`.
- [ ] **Step 4: The store.** Nothing to change here. `release.Store.Ensure` keeps the release's signed index alone, and the mirror, `Store.Handler`, serves every file that index lists for the release, which `Store.File` downloads the first time a node asks. So a node whose seed names `incus-linstor` gets that application's image as it gets Incus's. `TestMirrorFetchesThrough` in `release/mirror_test.go` shows it for a file that isn't in the store yet. Say so in the report.
- [ ] **Step 5: The key of `installed`.** What the modules seed is on the installed disks, so each node's applications from `module.SeedsOf` become an input of `installed`'s key, beside the release. `Layer.data` has the modules and the topology already. The test first, `TestInstalledIsKeyedByTheModulesApplications` in `layer/key_test.go`: an environment whose modules seed `incus-linstor` has another key for `installed` than one whose modules seed nothing. The row `installed` of SPEC 5.7's table of layers says so too.
- [ ] **Step 6:** Run the tests. Commit per package: `module: Give a module a part in a node's seeds`, `install: ...`, `seed: Refuse a second primary application`, `incusos: ...`, `layer: Key the installed layer by what the modules seed`, and SPEC 5.7 as `docs: ...`.

### Task 3: The settings, the seed, and LINSTOR brought up by hand

**Files:**
- Create: `linstor/module.go`, `linstor/settings.go`, `linstor/settings_test.go`
- Create: `examples/cluster-linstor/virga/topology.yaml`, `go.mod`, `go.sum`, `main.go` (what `virga init` writes with `linstor.Module{}` added, for now)

**Interfaces:**
- Produces:

```go
// Settings is the linstor section of a topology.
type Settings struct {
	Pool       string   `json:"pool" yaml:"pool"`               // the Incus pool
	Drives     []string `json:"drives" yaml:"drives"`           // each member's drives for LINSTOR
	Layout     string   `json:"layout,omitempty" yaml:"layout,omitempty"`
	Diskless   []string `json:"diskless,omitempty" yaml:"diskless,omitempty"`
	PlaceCount int      `json:"place_count,omitempty" yaml:"place_count,omitempty"` // 2 when 0
}

func SettingsOf(t *topology.Topology) (*Settings, error) // nil without the section

// Module is Virga's linstor module.
type Module struct{} // Name "linstor", Reads ["incusos", "cluster"]
var _ module.Seeder = Module{} // incus-linstor for every node, when the topology has the section
```

`examples/cluster-linstor/virga/topology.yaml`:

```yaml
name: cluster-linstor
domain: virga.test
timezone: UTC

nodes:
  - name: node-1
    drives: [{name: data}, {name: linstor}]
  - name: node-2
    drives: [{name: data}, {name: linstor}]
  - name: node-3
    drives: [{name: data}, {name: linstor}]

virtual:
  drives: {data: 4GiB, linstor: 4GiB}

modules:
  cluster:
    pools:
      - name: data
        driver: zfs
        drives: [data]
  linstor:
    pool: remote
    drives: [linstor]
```

- [ ] **Step 1: Tests first.** `TestSettingsOf`: the section above parses, `PlaceCount` reads as 2. A table of refusals, as the cluster module's `checkPools` refuses: no pool name, the pool's name is one of the cluster section's, no drives while not every node is diskless, a drive a node lacks, a drive a cluster pool is on, more than one drive and no layout, a diskless name that is no node. `TestSeeds`: with the section every node gets `incus-linstor`, without it none does.
- [ ] **Step 2:** Implement, run, commit as `linstor: Read the topology's section and seed the application`. `main.go` is what `virga init` writes with `linstor.Module{}` added, since `TestExamplesKeepWhatInitWrites` and `test/lint/examples.sh` take every `examples/*/virga` from this commit on. Commit the example's four files as `examples: Start cluster-linstor with its topology`.
- [ ] **Step 3: Bring LINSTOR up by hand,** on an environment this topology makes. Build the launcher into the scratchpad and run `virga env create --release <older>` from `examples/cluster-linstor`, in the background, which ends at `installed`. The items start from a cluster of one member, since item 8 joins node-2: run `virga cluster bootstrap --founder node-1`, interrupt it once it prints `step create pool data: done`, and give its record up with `virga operation abandon <id>`, or the join is refused. Then, through `virga env shell cluster-linstor` and the nodes' IncusOS API, follow the sequence below and write down what each request returns. Nothing from this step is committed but the findings, which go into the task's report and decide the wording of Tasks 5 to 8.
  1. `GET /os/1.0/applications/incus-linstor` on a node: the exact `friendly_version`. The environment is made on the older of two releases, not 202612182214, whose ISO doesn't boot, section 15.2, so that a staged version can be read too. Do that after item 10 and before item 8a. Offer the newer release with a program of a few lines that isn't committed: `substrate.Connect`, `env.Open(h, "cluster-linstor")`, `install.Offer` with a `release.Store` made as in `cli/release.go`, then a wait for Ctrl-C, since the mirror serves until the program ends. It takes no lock. A scenario with the harness's `c.Offer` can't stand in for it, since `harness.Start` holds the environment's lock until the test ends, and `virga cluster bootstrap` and `virga cluster join` are refused for as long. No command offers a release, and `virga incusos update --stage-only` refuses this cluster until phase 10, by its gate `no node runs incus-linstor`. With the program running, stage the release on one node with `POST /os/1.0/system/update/:check`, and read the version again before any reboot. Decisions 3 and 16 expect the newer satellite's version there while LINSTOR still has the node `ONLINE`. Where the two newest releases carry the same satellite, say so, and take a daily build as the newer one.
  2. The IncusOS pool `linstor` on the drive, as `incusos.StorageSteps` makes one, then `POST /os/1.0/system/storage/:create-volume` with `{"pool":"linstor","name":"linstor","use":"linstor"}`. Expected to work, as the user confirmed.
  3. `PUT /os/1.0/services/linstor` with `{"config":{"enabled":true}}`, and what the `GET` then says. Whether port 3366 answers.
  4. A Debian 13 container on node-1 with a `bridged` NIC on `uplink` and a static address, the controller installed from `packages.linbit.com/public trixie misc` at the satellite's version.
  5. `linstor node create node-1 <address> --node-type satellite`, and the node's connection status over time.
  6. `linstor storage-pool create zfs node-1 linstor linstor/linstor`, decision 17. After item 9's container, or its refusal, do the same with `zfsthin` on a pool made anew when `zfs` refused the volume, and note LINSTOR's and Incus's exact words for the refusal.
  7. `incus config set storage.linstor.controller_connection`, then `incus storage create remote linstor --target node-1` and the final create with `linstor.resource_group.storage_pool=linstor`.
  8. The same for node-2 up to its storage pool, then `virga cluster join node-2`, and which `member_config` keys Incus asks the node for.
  8a. Last of all, since the restore drops LINSTOR: decision 7, on an environment restored to `installed` and bootstrapped with `--founder node-1` up to its one member, which a bootstrap killed after its founder's steps leaves: `incus network create uplink --type=physical parent=uplink --target node-1`, then the create without a target. Whether a cluster of one member makes it. If it does, join node-2 and note what the join asks for the network and how it fails without an answer. A join into a cluster that has such a network is then a finding for phase 12, whose rejoin meets cluster-basic's `uplink`, and goes into its Delivers in section 14.
  9. A container on `remote`, then through golinstor's types what the REST API says of its resource: each volume's disk state, the connections, the replication states, `in_use`, the volume definition's size, each volume's allocated and usable size, and the properties Incus set on the definition.
  10. Right after item 8's join, and again after node-3's, ask each member for every other with `GET /1.0?target=<other>` and note whether any answers `Target cluster member is unavailable`, and for how long. Three joins without it and the wait of section 5.8 stays out of the bootstrap, as the table "What 9a left under this phase" says.
- [ ] **Step 4:** Delete the environment. Where a finding contradicts a decision or a constant above, change this plan before the task that rests on it, and tell the user.

### Task 4: `op.Through` and `cluster.MemberConfigurer`

**Files:**
- Modify: `op/op.go`, `layer/key.go` (`builders`), `runtime/workspace.go` (`checkRepository`), `cli/operation.go` (`operationHelp`), `cluster/join.go` (`joinStep`, `memberConfig`)
- Test: `op/op_test.go`, `layer/key_test.go`, `runtime/workspace_test.go`, `cluster/join_test.go`

**Interfaces:**
- Produces:

```go
// package op
// Through is a module whose part in an operation has hooks of its own.
type Through interface {
	// TakesPartThrough reports whether m answers a hook this module's part in d has.
	TakesPartThrough(d Definition, m module.Module) bool
}

// TakingPart are the modules that take part in d, directly or through one that does, in module order.
func TakingPart(modules []module.Module, d Definition) []module.Module

// package cluster
// MemberConfigurer is a module that answers for a joining member's own config.
type MemberConfigurer interface {
	MemberConfig(c *model.Cluster, a JoinArgs) []api.ClusterMemberConfigKey
}
```

- [ ] **Step 1: Tests.** `TestTakingPartThroughAnother`: a module that implements a second module's hook, where the second takes part in the operation and implements `Through`, is among them, and one that implements nothing isn't. `layer`: such a module's package is in the layer's code and, when it is a `seam.User`, the staged copy is in its data. `runtime`: a repository that can't be staged refuses an operation such a module takes part in, before its record. `cluster`, `TestJoinSendsAModulesMemberConfig`: the `PUT /1.0/cluster` body has the module's key after the topology pools'.
- [ ] **Step 2:** Implement. `layer`'s `builders`, `runtime`'s `checkRepository` and the CLI's help each ask `d.TakesPart(m)` today, and call `op.TakingPart` from here on. Run, commit per package.

### Task 5: The observer

**Files:**
- Modify: `go.mod`, `go.sum` (their own commit)
- Modify: `examples/cluster-linstor/virga/go.mod`, `go.sum`, `adapter/examples_test.go`, in the commit that has `linstor` import golinstor. `go mod tidy` then adds golinstor and four modules it needs to the example's `go.mod` as `// indirect`, `test/lint/examples.sh` wants the file tidy, and `TestExamplesKeepWhatInitWrites` fails on lines init's `go.mod` lacks
- Modify: `docs/SPEC.md` 15.2, a row on where Incus lists an instance volume's snapshots, below
- Create: `linstor/state.go`, `linstor/observe.go`, `linstor/client.go`, `linstor/observe_test.go`, `linstor/export_test.go`, `linstor/testdata/`

**Interfaces:**
- Consumes: `incusos.From(c).Nodes[node].Applications["incus-linstor"]`, whose `FriendlyVersion`, `Pinned` and `Unread` are read already. `incusos.NewClient(t.To(c, node), incusos.Endpoint{...})` for the service, since `incusos`'s own `endpoint` and `clientOf` aren't exported. `Target.To` holds a real node that isn't a member yet to its own certificate.
- Produces:

```go
// State is the linstor module's part of the model.
type State struct {
	Settings   *Settings            `json:"settings,omitempty"`
	Controller Controller           `json:"controller"`
	Members    map[string]Member    `json:"members"`    // by node
	Satellites map[string]Satellite `json:"satellites"` // by LINSTOR node name
	Resources  []Resource           `json:"resources"`
	Volumes    []VolumeDefinition   `json:"volumes"`
	Incus      []string             `json:"incus"`      // the volumes and snapshots Incus has in the pool, by LINSTOR's names, "containers/incus-volume-app/s1"
	Unread     string               `json:"unread,omitempty"` // why the controller's lists weren't read
}

type Controller struct {
	Connection string `json:"connection"` // storage.linstor.controller_connection, "" when unset
	Version    string `json:"version"`
	Project    string `json:"project"`    // of the instance it runs in, "" when none owns its address
	Instance   string `json:"instance"`
	Member     string `json:"member"`
	Unread     string `json:"unread,omitempty"`
}

type Member struct {
	Staged   string `json:"staged"`   // the satellite its next start runs, "1.35.3", decision 3
	Pinned   bool   `json:"pinned"`
	Enabled  bool   `json:"enabled"`  // the IncusOS service is switched on, which doesn't say that the satellite runs
	Diskless bool   `json:"diskless"`
	Unread   string `json:"unread,omitempty"`
}

type Satellite struct {
	Address      string   `json:"address"`
	Connection   string   `json:"connection"`    // "ONLINE", "OFFLINE", "VERSION_MISMATCH", ...
	StoragePools []string `json:"storage_pools"` // without DfltDisklessStorPool, which every node has
}

type Resource struct {
	Name      string    `json:"name"`
	IncusType string    `json:"incus_type"` // its definition's Aux/Incus/type, "containers"
	IncusName string    `json:"incus_name"` // its definition's Aux/Incus/name, "incus-volume-app"
	Snapshots []string  `json:"snapshots"`  // what follows Aux/Incus/snapshot-name/ in its definition's keys
	Replicas  []Replica `json:"replicas"`
}

type Replica struct {
	Node        string            `json:"node"`
	Diskless    bool              `json:"diskless"` // the flag DISKLESS, as a tie breaker has it
	InUse       *bool             `json:"in_use"`   // nil when its satellite gives no state: unknown, not false
	Deleting    bool              `json:"deleting"`
	Disks       []string          `json:"disks"`       // each volume's disk state
	Connections map[string]string `json:"connections"` // peer's LINSTOR node name to its connection state
	Replication map[string]string `json:"replication"` // peer's LINSTOR node name to its replication state
}

type VolumeDefinition struct {
	Resource string `json:"resource"`
	Number   int    `json:"number"`
	SizeKiB  int64  `json:"size_kib"`
	Exact    bool   `json:"exact"` // the resource definition's DrbdOptions/ExactSize
}

func From(c *model.Cluster) *State
```

What Task 3 saw of the REST API, and the types follow:

- **Peers have two names.** `layer_object.drbd.connections` is keyed by hostname, `node-2.virga.test`, and `state.replication_states` by LINSTOR's node name, `node-2`. A node's hostname is its property `NodeUname`, and `Connections` is translated through it. A connection's state is its `message`, `Connected` or `Connecting`.
- **golinstor v0.66.0 drops the replication states.** Its `client.VolumeState` has the disk state alone. So the module sends `GET /v1/view/resources` itself, through the HTTP client golinstor gets, and decodes `Replication` by a type of its own.
- **A satellite at `VERSION_MISMATCH` gives no state** of its replicas: no `in_use`, no disk states and no connections. That is why `InUse` is a `*bool`.
- **A disk state `Diskless` alone doesn't tell a tie breaker from a replica that lost its disk,** as DRBD is understood, not seen. The flag does.
- **The DRBD device's size isn't in it,** so there is no field for it in this stage unless the user decides otherwise. `usable_size_kib` reads 8 KiB over the exact size on every fresh volume with a disk and stayed the same when the device grew.
- **`State.Incus` has one string per volume and one per snapshot,** `<Aux/Incus/type>/<Aux/Incus/name>`, and `/<snapshot>` after its volume's for a snapshot. A resource definition has the first two as those properties, and a snapshot `s1` as the key `Aux/Incus/snapshot-name/s1`. So `Agrees` in Task 6 makes the same strings from `Resource` and compares, and parses none:
  - an instance's volume, Incus's `container` `app`: `containers/incus-volume-app`
  - an image, Incus's `image` `<fingerprint>`: `images/incus-volume-<fingerprint>`
  - a snapshot `s1` of that instance: `containers/incus-volume-app/s1`

  The observer makes them from what Incus lists. Incus's types are `container`, `virtual-machine`, `image` and `custom`, LINSTOR has `containers`, `virtual-machines`, `images` and `custom`. The name is the pool's `linstor.volume.prefix`, `incus-volume-` when unset, then the volume's name, and between them `<project>_` for a custom volume of any project and for an instance outside `default`. A container in `default` and an image were seen, the rest is read in Incus 7.8.0, `internal/server/storage/drivers/driver_linstor_utils.go` and `internal/server/project/project.go`.
- **Incus's list of a pool's volumes leaves snapshots out,** seen in Task 3 with `recursion=1` and read in Incus 7.7.0 and 7.8.0. So list the volumes of every project with `GetStoragePoolVolumesAllProjects`, and the snapshots of each volume that isn't an image with `GetStoragePoolVolumeSnapshotNames` in the volume's project, which Incus answers from its database. `recursion=2` has the snapshots too, but it asks LINSTOR for each unmounted volume's usage, and one that fails fails the whole list. The snapshots' list of an instance's volume is read and not seen, so give SPEC 15.2 a row that says so. Task 11 Step 3 sees it.

- [ ] **Step 1:** `go get github.com/LINBIT/golinstor@v0.66.0`, commit `go.mod` and `go.sum` alone.
- [ ] **Step 2: Write the failing tests** against an `httptest` server that answers as Task 3 recorded, and a fake node. The raw answers are in `.superpowers/sdd/2026-12-23-phase-9b-linstor-bootstraps/task-3b-files/rest/` of the main checkout, which git ignores, in the directories `zfsthin-app-running`, `zfsthin-app-stopped`, `zfsthin-app-snapshot` and `node-3-version-mismatch`. Copy what the tests answer with into `linstor/testdata/`, and check each file for secrets first. Every field `secret` is `<redacted>` there already, and nothing else was replaced. Leave `controller-properties.json` out, it has LINSTOR's default keystore passwords.
  - `TestObserveBeforeAnyController`: the key unset, so `Controller.Connection` is empty, nothing is unread, and each member has its staged version from `friendly_version` and its service's `Enabled`.
  - `TestObserveReadsTheController`: the version, the satellites with their connection and storage pools, `DfltDisklessStorPool` not among them, the app's resource with its two replicas and its tie breaker, their connections and replication states both by LINSTOR's node names, a volume definition with its exact size.
  - `TestObserveASatelliteOfAnotherVersion`, on `node-3-version-mismatch`: node-3's replicas have an unknown `InUse`, not false, and its peers have it at `Connecting`.
  - `TestObserveFindsTheControllersInstance`: the instance whose address is the connection's host gives the project, the name and the member. Read instance addresses with `GET /1.0/instances/<name>/state` for the instances of the default project alone, and only while `Controller.Instance` is unknown.
  - `TestObserveAControllerThatDoesNotAnswer`: `Controller.Unread` and `Unread` have the reason, the members are read, and `Observe` returns no error. The same for one that accepts and never answers, within `module.RequestTimeout`.
  - `TestObserveLeavesOutSecrets`: a property `DrbdOptions/Net/shared-secret`, an `Aux/.../token`, the field `secret` of a resource definition's `layer_data[].data` and that of a resource's `layer_object.drbd.drbd_resource_definition` reach no field, each with a value the test gives it. A snapshot named `token` is kept.
  - `TestClientTakesNothingFromTheShell`: with `LS_USERNAME`, `LS_PASSWORD`, `LS_CONTROLLERS`, and `LS_BEARER_TOKEN_FILE` and the `LS_*_FILE` certificate variables at readable files the test writes, a valid certificate and key among them, the request goes to the connection's address without an `Authorization` header or a client certificate, and nothing is written to stderr. An assertion of its own, with `LS_ROOT_CA_FILE` at a file that isn't there: `Controller.Unread` has the error of `NewClient`, and `Observe` returns none.
  - `TestStateRoundTrips`.
- [ ] **Step 3:** Implement. The module's client is golinstor's, made from the connection in the model, its transport passed through the target's `Wrap` unless that is nil. `client.NewClient` takes credentials, certificates and the controller's address from the shell's `LS_*` variables and logs every request to stderr, so an operator's credentials for another controller would be sent to this one. Give it `BaseURL`, an `HTTPClient` of the module's own, `BasicAuth` with an empty `BasicAuthCfg`, `BearerToken("")` and `Log(nil)`, or a logger into the action's log. No option helps where a variable names a file that can't be read: `NewClient` fails before it applies one, and its error is then the reason in `Controller.Unread`.

  A `linstor` section that `SettingsOf` refuses leaves `State.Settings` nil and is no error of `Observe`, or the gate of Tasks 7 and 8 over it is never reached.
- [ ] **Step 4:** Run. Commit as `linstor: Observe the controller, the satellites and the volumes`, and SPEC 15.2's row as `docs: ...`.

### Task 6: The checks

**Files:**
- Create: `linstor/checks.go`, `linstor/checks_test.go`

**Interfaces:**
- Produces: `Synced model.Check`, `SatelliteOnline(member string) model.Check`, `Idle`, `Agrees`, `StagedMatchesController(member string)`, and `ControllerAnswers model.Check`, which holds when the connection is set, the controller is read and its version is the one every member has staged.

`NoDrift` of section 6.4 isn't built in this stage unless the user decides otherwise, since the REST API doesn't have a DRBD device's size, and on `usable_size_kib` every fresh volume would read as drifted by 8 KiB.

`Synced` takes a disk `Diskless` on any replica, as section 6.4 has it, and doesn't consult `Replica.Diskless`.

`Agrees` compares two sets of strings. One is `State.Incus`, which Task 5 fills with the names LINSTOR has for what Incus lists. The other is made from each `Resource` with an `IncusType`: `<IncusType>/<IncusName>`, and `<IncusType>/<IncusName>/<snapshot>` for each of its `Snapshots`. It names what one side has and the other lacks. A resource without an `IncusType` isn't Incus's and is left out. Nothing is parsed or translated here:

- an instance's volume, Incus's `container` `app`: `containers/incus-volume-app`
- an image, Incus's `image` `<fingerprint>`: `images/incus-volume-<fingerprint>`
- a snapshot `s1` of that instance: `containers/incus-volume-app/s1`

No other type was seen, `virtual-machines` and `custom` are read in Incus's source.

`Idle` doesn't hold while a replica's `InUse` is unknown, and names the node, or a power-off could pass on a node nobody asked.

A satellite at `VERSION_MISMATCH` reads `OFFLINE` each time it reconnects, for up to 10 s as Task 3 saw. So the reports of `Synced` and `SatelliteOnline` for `OFFLINE` say that a satellite of another version than the controller's reads so for a moment too. A wait rides it out. A gate reads once and can refuse on it, which no operation of this stage meets.

- [ ] **Step 1: Decide tests,** one per row of section 6.4's table but `NoDrift`'s, on states built in the test: `TestSynced` with `ONLINE`, `VERSION_MISMATCH`, a replica being deleted, a disk `Inconsistent`, a tie breaker's disk `Diskless`, which holds, a peer `Connecting`, a replication state `SyncTarget`, and a `StandAlone` connection whose report `model.WontRecover` marks. `TestSyncedWhenUnread` fails with the reason. `TestIdle`, with a replica in use and with one whose `InUse` is unknown. `TestAgrees`, with an instance's volume, an image and a snapshot as written above, each missing on either side, and a resource that isn't Incus's. `TestSatelliteOnline`, whose report for `VERSION_MISMATCH` says the member runs another satellite than the controller until it reboots, `TestStagedMatchesController`, `TestControllerAnswers` with a version that differs, whose error `model.WontRecover` marks, so a wait fails at once.
- [ ] **Step 2:** Implement. `Module.Checks` lists `Synced` and `Agrees` for `virga status`. Run, commit as `linstor: Check sync and what Incus and LINSTOR know`.

### Task 7: Its part in bootstrap

**Files:**
- Create: `linstor/bootstrap.go`, `linstor/steps.go`, `linstor/bootstrap_test.go`
- Modify: `incusos/storage.go` (`PoolSpec` gains the volume's name and its use, `incus` when empty)

**Interfaces:**
- Consumes: `cluster.Bootstrapper`, `incusos.StorageGates(p, c, node, pools)`, `incusos.StorageSteps(p, c, node, pools, wipe)`, `plan.Hooks[ControllerHost](p)`, `op.Through`.
- Produces:

```go
// ControllerHost is a module that brings the LINSTOR controller, since where it runs is the repository's to decide.
type ControllerHost interface {
	// Controller adds what makes storage.linstor.controller_connection name a controller that answers at the satellites' version.
	Controller(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs)
}

var _ cluster.Bootstrapper = Module{}
var _ op.Through = Module{}

// Version is the one satellite version every node of c has staged, and an error that names the nodes when they differ or one is unread.
func Version(c *model.Cluster) (string, error)
```

`TakesPartThrough(d, m)` holds where `d` is `cluster.Bootstrap` and `m` is a `ControllerHost`, and for no other operation. Otherwise the example's `controller` counts in a join too, and a join checks the repository.

The entries `ClusterFormed` adds, in order, where the topology has the section:

1. Gates: `the linstor section`, over `SettingsOf`, so a wrong section is refused with exit code 2 before any step, as the cluster module's gate `topology` does (`topologyGate` in `cluster/join.go`). Where it fails on the plan's model, linstor adds nothing else. Then `every node runs incus-linstor`, and `one satellite version`, from `Version`.
2. The founder's storage, `incusos.StorageGates` and `StorageSteps` for the pool `linstor` with the volume `linstor`, use `linstor`. A diskless founder has none.
3. Step `enable <founder>'s satellite`, `PUT /1.0/services/linstor` on its IncusOS API, by a client on `a.To(c, node)`, since Task 8 uses the step on a node that isn't a member yet. Done: `Members[founder].Enabled`, which says that the service is switched on and not that the satellite runs. It listens 2 to 4 s later.
4. Each `ControllerHost`'s entries.
5. Wait `the controller answers`, `ControllerAnswers`, 5 minutes.
6. Step `register <founder> in LINSTOR`, a satellite node at the founder's address. Done: `Satellites[founder]` at that address. A node listed at another address fails it, final. A satellite that doesn't answer yet is registered all the same, with 201 and a warning that golinstor's `Nodes.Create` returns no error for.
7. Wait `SatelliteOnline(founder)`, 2 minutes. It came `ONLINE` within 8 s in Task 3. Step 8 needs it: before `ONLINE`, LINSTOR answers a storage pool's create with 500 and `The satellite does not support the device provider ZFS`.
8. Step `create LINSTOR's storage pool on <founder>`, of the kind `zfsthin`, `ZFS_THIN` in the REST API, decision 17, its property `StorDriver/StorPoolName` `linstor/linstor`. Done: `linstor` among the satellite's storage pools. Left out for a diskless founder.
9. Step `create the Incus pool <pool>`: pending on the founder, then created with `linstor.resource_group.storage_pool` and `linstor.resource_group.place_count`. Done: the cluster module's part has the pool `Created` on the founder.

LINSTOR answers the creates of steps 6 and 8 with 500 when the node or the storage pool exists. So each `Do` reads first or takes `already exists` as done, or a request sent again after a lost answer fails the step.

Postconditions: every member's satellite is `ONLINE`. That the pool is `Created` on every member is the cluster module's `every pool is created on every member` already, which goes through every pool Incus has.

- [ ] **Step 1: Decide tests** on recorded models of the reference topology with a linstor part built in the test: `TestBootstrapPlan` lists the entries above by name in order, after the cluster module's and before the joins. `TestBootstrapWithoutTheSection` adds nothing. `TestBootstrapGates` refuses a node without the application, two satellite versions and a wrong `linstor` section, which leaves the plan without a step or a wait of linstor's. `TestBootstrapGatesHoldBeforeAController`: every gate of a whole bootstrap plan, the joins' included, holds on the model before any controller, its key unset. Task 8's gate comes under it. `TestBootstrapCallsTheControllerHook` with a test module, whose entries sit between 3 and 5. `TestBootstrapWithNoHook` has the wait alone, and its timeout's text says to set the key and resume. `TestControllerAtAnotherVersionFailsAtOnce`. `TestRegisterRefusesANodeAtAnotherAddress`. `TestTakesPartThrough`: a `ControllerHost` in `cluster.Bootstrap`, and not in `cluster.Join`.
- [ ] **Step 2: Do tests** for steps 3, 6, 8 and 9 against Task 5's fakes. Steps 6 and 8 also where LINSTOR already has the node or the storage pool.
- [ ] **Step 3:** Implement, run, commit as `incusos: Give a pool's volume a name and a use` and `linstor: Bring LINSTOR up once the cluster is formed`.

### Task 8: Its part in join

**Files:**
- Create: `linstor/join.go`, `linstor/join_test.go`

**Interfaces:**
- Consumes: `cluster.Joiner`, `cluster.MemberConfigurer`, the steps of Task 7.
- Produces: `var _ cluster.Joiner = Module{}`, `var _ cluster.MemberConfigurer = Module{}`.

`BeforeJoin` adds: the gate `the linstor section, for <node>`, Task 7's over `SettingsOf`, alone where it fails on the plan's model, the gate `<node>'s satellite is the controller's version`, on the node's staged version, the node's storage as in Task 7, `enable <node>'s satellite`, `register <node> in LINSTOR`, the wait `SatelliteOnline(node)` and the node's storage pool. `AfterJoin` adds nothing: the cluster module's own wait covers the pool on the member. `MemberConfig` gives the pool's `source`, whose value is the pool's own name. A join passes without it too, but the member then has no `source` where the founder has one.

The first gate has the node in its name because a bootstrap's plan has Task 7's gate and one of these for each joiner, and `Plan.Validate` refuses a name that is in the plan twice.

A step that asks the joining node itself goes through `a.To(c, node)`, `func (a *plan.Action) To(c *model.Cluster, node string) *module.Target`, with `c` the plan's model. `incusos`'s storage steps do so already, and `enable <node>'s satellite` has to. With `a.Target` alone a real node is asked for the cluster's certificate, which it doesn't have before it joins.

The gate on the version holds while `storage.linstor.controller_connection` is unset, since a bootstrap's plan has the join entries and its gates are checked before a controller exists. Task 7's gate `one satellite version` covers the bootstrap. A `virga cluster join` on a cluster whose key is unset fails at `register <node> in LINSTOR`, with that as the reason.

- [ ] **Step 1: Decide tests.** `TestJoinPlan`: the entries by name, between the clear step and the node's local storage. `TestJoinGateRefusesAWrongSection`, `TestJoinGateRefusesAnotherVersion`, `TestJoinGateHoldsWithTheKeyUnset`, `TestJoinOfADisklessNode`, `TestJoinResumesAfterTheSatelliteCameOnline`, where the model has the satellite `ONLINE` and no storage pool and only that step is left to do. `TestMemberConfig`. `TestEnableAsksTheJoiningNodeByItsOwnCertificate`: a node with an `OwnCertificate` in the model is asked for that one.
- [ ] **Step 2:** Implement, run, commit as `linstor: Bring a node's satellite online before it joins`.

### Task 9: A real node joins a cluster that is formed

**Files:**
- Modify: `module/observe.go`, `module/target.go` (`Target`), `model/model.go` (`Node`), `cluster/join.go`, `runtime/target.go`, `docs/SPEC.md` 7.2 and 12
- Test: `module/observe_test.go`, `cluster/join_test.go`, `runtime/target_test.go`

Decision 14. `model.Node` gains `Presented string`, the SHA-256 of the certificate a node that isn't a member presented when it was read unverified. `module.Target` gains `Pins map[string]string`, node to the PEM it is pinned to, which the join's plan fills from the model and a resume from the recorded one.

- [ ] **Step 1: Tests on fakes.** `TestObserveARealNodeThatIsNoMember`: a real cluster whose certificate is expected and a topology node that presents its own. The node is read, `Presented` has its fingerprint, and the members are still verified against the cluster's. `TestJoinNotesTheFingerprint`: the plan's notes have `<node> at <address> presents the certificate <fingerprint>, which nothing has verified`. `TestJoinPinsWhatThePlanSaw`: the join's requests to the node fail when it presents another certificate than the model has. `TestJoinOfARealNode`: the whole join on fakes, section 14's test.
- [ ] **Step 2:** Implement. Rewrite the last paragraph of section 7.2's "Before the cluster has a remote" and section 12's line "A real node can't join a cluster that is formed". Commit per package.

### Task 10: The image trusts the certificate its cluster is reached with

**Files:**
- Modify: `incusos/media.go`, `op/op.go` (`LocalInput.ClientCertificate func(remote string) (string, error)`), `cli/operation.go` (`localCommand`, which fills it)
- Test: `incusos/media_test.go`, `cli/cli_test.go`

- [ ] **Step 1: Tests.** `TestMediaTakesTheRemotesCertificate`: with `--remote home` and a client configuration whose remote `home` has a certificate of its own, the `incus` seed trusts that one. `TestMediaOfARemoteTheClientLacks` exits 2 and names the remote. Without `--remote` the client's own goes in.
- [ ] **Step 2:** Implement, run, commit as `incusos: Put a remote's own certificate into its nodes' images`.

### Task 10a: A root's providers are named, and tofu's environment is a list

The user's decision, from 9a's whole-branch review: "Virga refuses a root that needs a provider the seam manifest doesn't name, before anything is applied, and an allowlist for tofu's environment comes on top. An allowlist alone doesn't do it, since providers also read credentials from files in the home directory." Today everything of the shell but `TF_*` and three `INCUS_*` variables reaches tofu, section 6.6, so a root with a second provider would apply from an empty state against whatever the shell's credentials reach.

**Files:**
- Modify: `seam/manifest.go` (`Manifest.Providers`), `seam/workspace.go` and `runtime/workspace.go`, since the apply's step has the `seam.Workspace` alone and that doesn't carry the manifest, `tofu/apply.go`, `examples/cluster-basic/virga/seam.go`, `docs/SPEC.md` 6.6 and 7.3. What `virga init` writes has no manifest, so `adapter/template/` stays as it is
- Test: `seam/manifest_test.go`, `tofu/apply_test.go` with the fake `tofu/testdata/tofu`, `tofu/backend_test.go` with a root of its own beside `tofu/testdata/remote-backend` for the real tofu

**Interfaces:**
- Produces: `Manifest.Providers []string`, each a provider's source as `required_providers` writes it, `lxc/incus`. Task 11's `seam.go` names `lxc/incus`.

Decisions, held against the code in Task 1:

- **What a root needs is asked of tofu, not parsed, and before `tofu init` fetches a provider if tofu can answer there.** `just test` downloads nothing, section 10.2, and a provider the manifest doesn't name is then never downloaded. Find out first, on the real tofu, what `tofu providers` answers for a root and its local modules. Task 1 tried OpenTofu 1.13.12 on a root with a backend override as Virga writes one:
  - After `tofu get` alone it refuses with `Backend initialization required`.
  - After an `init` with `-plugin-dir` at an empty directory, which fails and downloads nothing, it lists every provider, a module's too, and one that no `required_providers` names.
  - A dependency lock file in the root makes it refuse with `Required plugins are not installed`, until the file is set aside.
  - That `init` leaves the empty directory in `TF_DATA_DIR` as `plugin_path`, and a plain `init` after it still uses it. So ask with a `TF_DATA_DIR` of its own.

  If none of this holds up, the step reads them after `tofu init` and before `tofu apply`, from `tofu providers` or the dependency lock file in the copy, whichever a run on the real tofu shows to be complete for a module's provider.
- **The refusal.** A provider the manifest doesn't name fails the step, final: `the root needs the provider <source>, and the seam manifest doesn't name it, so nothing was applied. Name it in Providers once its settings come from an environment file`. tofu's built-in provider, `terraform.io/builtin/terraform`, needs no naming. "Before anything is applied" holds after `init` too, which downloads a provider and runs none of its code.
- **A manifest that names a provider the root doesn't need** is no error.
- **The allowlist** is what tofu and its plugins need to run and to fetch a provider: `PATH`, `HOME`, `TMPDIR`, the proxy and certificate variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` and their lowercase forms, `SSL_CERT_FILE`, `SSL_CERT_DIR`), and what Virga sets itself: `INCUS_CONF`, `INCUS_GLOBAL_CONF`, `TF_DATA_DIR`, `TF_PLUGIN_CACHE_DIR` and `TF_IN_AUTOMATION`. `HOME` stays, since tofu and git need it, which is why the refusal comes first. The list is a variable of the package with a test that holds it, not a setting.

- **tofu's CLI configuration is decided here too, both directions together.** A file such as `~/.tofurc` reaches tofu today, and its `dev_overrides` or a mirror can swap a provider for a local build, so a test runs a provider the lock file doesn't name. And `TF_CLI_CONFIG_FILE` is dropped with the other `TF_` variables, so an operator who applies with a provider override tests without it. Put the choice to the user before Step 1: either the test runs with the operator's CLI configuration, named and hashed into the layer's key, or with none, `TF_CLI_CONFIG_FILE` pointed at an empty file Virga writes.

- [ ] **Step 1: Tests first.** `TestApplyRefusesAProviderTheManifestDoesNotName` on the fake, which is to answer with two providers and gets its own `FAKE_TOFU_*` settings through the environment today: the step fails before `apply` runs, and passes once the manifest names both. `TestApplyGivesTofuTheListedEnvironmentAlone`: a variable that isn't on the list, `AWS_SECRET_ACCESS_KEY` for one, is missing from what the fake saw, and each listed one that was set is there. On the real tofu, beside `TestTheOverrideReplacesARemoteBackend`: a fixture root whose local module requires a second provider is refused by its source, with no provider downloaded. If the real tofu can't answer before `init`, this test stays on the fake and the task's report says why.
- [ ] **Step 2:** Implement, `just check`, `just test`. Commit as `seam: Name the providers a root may need` and `tofu: Refuse a provider the manifest doesn't name, and list what reaches tofu`.
- [ ] **Step 3:** `examples/cluster-basic/virga/seam.go` names `lxc/incus`, and `just example cluster-basic` passes. Commit as `examples: Name cluster-basic's provider`.
- [ ] **Step 4:** SPEC 6.6's bullet on tofu's environment and 7.3's manifest. Commit as `docs: ...`.

### Task 11: `examples/cluster-linstor`

**Files:**
- Create: the rest of `examples/cluster-linstor/`
- Modify: `adapter/examples_test.go` (decision 1), `test/example/example_test.go` (Steps 3 and 4), `docs/SPEC.md` (Step 3's row of 15.2)

`versions.tf`, `.gitignore`, `secrets.auto.tfvars.example` and `.terraform.lock.hcl`: cluster-basic's. There is no `backend.tf`, the example keeps its state in a local file as cluster-basic does.

`variables.tf`: cluster-basic's four variables, and:

```hcl
variable "linstor_controller" {
  description = "The LINSTOR controller's address on the members' LAN."
  type = object({
    address = string
    prefix  = number
    gateway = string
  })
}

variable "linstor_controller_member" {
  description = "Placement: the member the LINSTOR controller runs on. At bootstrap it is the founder."
  type        = string
}
```

`main.tf`:

```hcl
# The cluster's own services: local storage, and the members' LAN without a network of the cluster,
# since the controller is made before the other members join.
resource "incus_profile" "infrastructure" {
  name = "infrastructure"

  device {
    name = "root"
    type = "disk"

    properties = {
      path = "/"
      pool = "data"
    }
  }

  device {
    name = "eth0"
    type = "nic"

    properties = {
      nictype = "bridged"
      parent  = "uplink"
    }
  }
}

# The controller's package comes from virga/controller, at the version the members' satellites run.
resource "incus_instance" "linstor_controller" {
  name     = "linstor-controller"
  image    = "images:debian/13/cloud"
  profiles = [incus_profile.infrastructure.name]
  target   = var.linstor_controller_member

  config = {
    "boot.autostart.priority" = "100"
    "cloud-init.network-config" = yamlencode({
      version = 2
      ethernets = {
        eth0 = {
          addresses   = ["${var.linstor_controller.address}/${var.linstor_controller.prefix}"]
          nameservers = { addresses = [var.linstor_controller.gateway] }

          # Debian 13's cloud-init refuses "default" here, and the container then gets no address.
          routes = [{ to = "0.0.0.0/0", via = var.linstor_controller.gateway }]
        }
      }
    })
  }

  wait_for {
    type = "cloud-init"
  }
}

# Incus asks the controller for its version when this is set, so it is applied once the controller answers.
resource "incus_server" "linstor" {
  depends_on = [incus_instance.linstor_controller]

  config = {
    "storage.linstor.controller_connection" = "http://${var.linstor_controller.address}:3370"
  }
}

resource "incus_network" "uplink_member" {
  for_each = toset(var.members)

  name   = "uplink"
  type   = "physical"
  target = each.value

  config = {
    parent = "uplink"
  }
}

resource "incus_network" "uplink" {
  depends_on = [incus_network.uplink_member]

  name = "uplink"
  type = "physical"
}

# The app's disk is on the pool the linstor module made at bootstrap.
resource "incus_profile" "app" {
  name = "app"

  device {
    name = "root"
    type = "disk"

    properties = {
      path = "/"
      pool = "remote"
    }
  }

  device {
    name = "eth0"
    type = "nic"

    properties = {
      network = incus_network.uplink.name
    }
  }
}

resource "incus_instance" "app" {
  depends_on = [incus_server.linstor]

  name     = "app"
  image    = "images:alpine/3.25"
  profiles = [incus_profile.app.name]
  target   = var.app_member

  config = {
    "environment.APP_TOKEN" = var.app_token
  }
}
```

`environment.auto.tfvars`: cluster-basic's with the remote `linstor`, and:

```hcl
linstor_controller = {
  address = "192.0.2.101"
  prefix  = 24
  gateway = "192.0.2.1"
}
```

`placement.auto.tfvars`:

```hcl
# Which member runs what. Operators, operations and tests edit this file alike.
linstor_controller_member = "node-1"
app_member                = "node-2"
```

`virga/main.go`: init's, with `linstor.Module{}`, `tofu.Module{}` and `controller.Module{}` after `cluster.Module{}`, `Layers: []layer.Layer{cluster.Clustered}` and `Seam: &seamManifest`.

`virga/seam.go`: cluster-basic's, both environment files, with the controller's address in `environment`: `f.Subnet`'s host `.101`, its prefix length and `f.Gateway`.

`virga/controller/module.go`, the example's own module:

```go
// Module brings the LINSTOR controller: an instance the tofu code makes, with the package this module installs.
type Module struct{} // Name "controller", Reads ["incusos", "cluster", "linstor", "tofu"], an empty part

var _ linstor.ControllerHost = Module{}
var _ seam.User = Module{}

func (Module) Controller(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs)
```

Its entries: step `the controller's placement names the founder`, decision 6, which reads `linstor_controller_member` from the staged copy's placement file. `tofu.Entries` with the target `incus_instance.linstor_controller`. Step `install linstor-controller <version>`, which runs `install.sh`, embedded, in the instance through the Incus exec API with the staged version from `linstor.Version` as its argument, within 10 minutes that its `Do` keeps itself, since a step's `Deadline` is for its `Done` alone. Done: nothing, since the controller isn't in the model until the connection is set. `tofu.Entries` with the target `incus_server.linstor`.

`virga/controller/install.sh`:

```sh
#!/bin/sh
# Installs linstor-controller at the version given, from LINBIT's public repository. Safe to run again.
set -eu

version="$1"
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y ca-certificates curl gpg
curl -fsSL https://packages.linbit.com/package-signing-pubkey.asc | gpg --dearmor --yes -o /usr/share/keyrings/linbit.gpg
echo "deb [signed-by=/usr/share/keyrings/linbit.gpg] http://packages.linbit.com/public trixie misc" > /etc/apt/sources.list.d/linbit.list
apt-get update

package=$(apt-cache madison linstor-controller | awk -v v="$version" '$3 ~ "^" v "-" { print $3; exit }')
if [ -z "$package" ]; then
    echo "packages.linbit.com has no linstor-controller $version" >&2
    exit 3
fi

# The controller depends on linstor-common of its own version, and apt would take the newest.
apt-get install -y "linstor-controller=$package" "linstor-common=$package" linstor-client
systemctl enable --now linstor-controller
```

`virga/cluster_test.go`, with `//go:build virga`, `package main` and `appRunsOn` as cluster-basic's has them:

```go
// TestAppRunsOnLINSTOR starts from the cluster with LINSTOR up, applies the root and moves the app.
func TestAppRunsOnLINSTOR(t *testing.T) {
	c := harness.Start(t, setup, cluster.Clustered, nil)

	c.Eventually(t, linstor.ControllerAnswers)
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		c.Eventually(t, linstor.SatelliteOnline(member))
	}

	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	c.Check(t, appRunsOn("node-2"))
	c.Eventually(t, linstor.Synced)
	c.Check(t, linstor.Agrees)

	c.Placement(t, func(p *seam.Placement) { p.Set("app_member", "node-3") })
	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	c.Check(t, appRunsOn("node-3"))
	c.Eventually(t, linstor.Synced)
}
```

- [ ] **Step 1: Tests of the example's module,** in `virga/controller/module_test.go`, on a `plan.Action` the test makes, its `Workspace` with `seam.NewWorkspace`. The example is a Go module of its own, so it can't import `internal/fake`: `TestPlacementMustNameTheFounder` with `--founder node-2` and the placement on node-1, whose error has both names. `TestInstallRunsAgainAfterAFailure`: the exec's command is `sh -s <version>` with the script on stdin, and an exit code 3 is final with the script's last line. `TestControllerEntries`: the four names in order.
- [ ] **Step 2:** Write the files, `README.md` included, in the shape of cluster-basic's with its steps for a copy: what the example adds to cluster-basic, the outside hosts a run asks, decision 9, and that it has no `platform` layer yet. Extend `TestExamplesKeepWhatInitWrites` with decision 1's three files. It compares the `go.mod` lines exactly (`adapter/examples_test.go:45`), so where `virga/controller` imports `lxc/incus` or `hcl`, whose `// indirect` lines `go mod tidy` then turns into direct requirements, the test has to allow those lines too, beside golinstor's of Task 5.
- [ ] **Step 3: Run it.** `just example cluster-linstor`, in the background. The driver's `no checkout`, `nowhere` and `stale` steps name the layer `platform`, and its `layers` wants four. Here the last of three is `clustered`, which an edit of `main.tf` makes stale too, since the example's module works on the staged copy. The `stale` step, for this example, also appends a comment to `virga/controller/module.go` and expects `clustered` stale with `package cluster-linstor/virga/controller changed`. Fix what the run finds, each fix with its test. On the run's environment, before the driver's `delete` step, look at two things Task 3 didn't show. Take a snapshot of the app, and see where Incus lists an instance volume's snapshots and that `linstor.Agrees` holds with one, then bring SPEC 15.2's row of Task 5 in line. And see whether the bootstrap's joins, which come right after each other, meet `Target cluster member is unavailable`, which the table "What 9a left under this phase" waits for.
- [ ] **Step 4: Record a model** of the bootstrapped cluster with the app on it, `test/models/linstor.json`, with `virga model record` before the driver's `delete` step. `VIRGA_RECORD` is the system tests' alone, `recordModel` in `test/system/cli_test.go`, so the driver has to gain it. The recording has a part `controller`, the example's module's, which the `model.Codec` of the tests that load it has to name. Then point the decide tests of Tasks 6 to 8 at it where they built their state by hand.
- [ ] **Step 5: Cut the outside off once.** Start the scenario with the nodes' route to `packages.linbit.com` dropped on the environment's bridge, and see decision 9 as written: the step's failure, the resume after the route is back. This is a run by hand, and its output goes into section 14.
- [ ] **Step 6:** `just check`, `just test`, `just example all`. Commit as `examples: Add cluster-linstor`, `tests: ...`, `docs: ...`.

### Task 12: SPEC.md as built, and the pull request

- [ ] **Step 1:** Section 6.4: drop "Contract depth" for what this stage built, with the topology's section, the bootstrap's and the join's entries as built, and `ControllerHost`. Sections 5.4 and 6.2 for the seeds and `--remote`. Section 6.1 for `op.Through`. Section 6.3 for `MemberConfigurer`. Section 7.2 and 12 for decision 14. Section 8.1 for decision 8. Section 15.2 gains a row for each upstream fact Task 3 saw. `NoDrift` and the size of a volume's DRBD device weren't built in this stage, while 6.4 and section 14 promise both, and what becomes of that is the user's decision. Ask the controller for it before touching those lines of 6.4 and of section 14, in Step 2 too, and drop nothing silently.
- [ ] **Step 2:** Section 14 "Phase 9b": Proven by, with the commit, the release, the satellite's version, the times and Step 5's output. Settles: decision 14, decision 7's reason as Task 3 found it, decision 17's kind with the refusal's words, that `friendly_version` is the staged version, and what else Task 3 found that the sources didn't say.
- [ ] **Step 3:** Each deferred finding goes under the phase that will fix it, and so does each finding of "What 9a left under this phase" that this stage didn't take. Commit as `docs: Describe LINSTOR's bootstrap as built`.
- [ ] **Step 4:** Ask before pushing. Open the pull request with `fj`, titled "Bootstrap a cluster with LINSTOR storage, its controller brought by the repository's own tofu code".
