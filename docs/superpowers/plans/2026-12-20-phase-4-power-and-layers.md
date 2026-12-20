# Phase 4: Power and Layers Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga cluster poweroff` and `poweron` stop and start a whole cluster, `virga env stop` and `start` run them on a virtual one, and an environment's layers are kept as snapshots that are restored by key or built, so a test starts from `clustered` in seconds.

**Architecture:** `cluster` gains the two power operations, the `Infrastructure` hook and the list of apps a power-off stopped, which it keeps. `layer` declares a layer as a value and computes its key from the key below, its data and the code that builds it, hashed with `go list` in a source tree or from the build info of a released binary. `env` stores a layer as one snapshot name on every machine and a manifest on the project. `runtime` ties them together: it stops and starts an environment through the power operations, restores a layer by its key and builds the ones above the highest that still matches. `cli` adds `virga env start`, `stop`, `rebuild` and `snapshot`, and `harness.Start` is the same path for a test.

**Tech Stack:** Go 1.26.10, `github.com/lxc/incus/v7` (`client`, `shared/api`), `github.com/lxc/incus-os/incus-osd/api`, `github.com/spf13/cobra`, the `go` tool itself for `go list -deps -json`, `runtime/debug` for the build info. No new dependency.

**Spec:** `docs/SPEC.md` section 14 "Phase 4: power and layers", which draws on sections 5.2 "Snapshots", 5.5 "What a module keeps", 5.6, 5.7, 5.8, 6.1, 6.2 "Reaching a node's IncusOS API", 6.3 "Infrastructure and apps", "`virga cluster poweroff`" and "`virga cluster poweron`", 7.2, 7.4, 9 and 10.1. Read those before a task. Where this plan and the spec differ, the spec is right, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`, Go 1.26.10. Package names are the ones in SPEC 5.1. This phase adds `layer` and `harness`.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. This phase adds none.
- **Name the remote in every incus command,** `virga:` for test machines. This workstation's default remote is a production cluster.
- **Nothing of this phase is run against a real cluster.** No command with `--cluster`, by an executor or by anyone on the executor's behalf, never `go run` or a fresh build with `--cluster`, never `--yes` with it. The paths behind `--cluster` are proven on the fakes of `internal/fake`.
- The engine imports no module. `incusos` and `cluster` are imported by `cmd/virga`, by each other's public parts and by `test/` only. A module never imports cobra. `test/lint/engine-imports-no-module.sh` enforces both. `harness` is engine.
- Operations and observers never use the incus-agent, SPEC 7.2. A node's journal and a restart of its Incus go through the IncusOS API.
- Faults and the harness take an environment, never a real cluster. `harness.Start` has no way to name a remote.
- The model, a record, a manifest and the run's log hold no secrets.
- Nothing is reused silently. A snapshot is restored when its key matches, or with `--reuse-stale` and a line that says what changed.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values from the spec: a layer's snapshot is named by the layer's name and the first 12 characters of its key, a manifest is the project's `user.virga.manifest.<layer>.<key>`, the layer the machines run from is `user.virga.layer`, kept state is `user.virga.kept.<module>`, a member is powered off with `POST /1.0/system/:poweroff` and its Incus restarted with `POST /1.0/applications/incus/:restart`, both on its IncusOS API, a wait polls every 10 seconds, the stuck member's journal line is `Failed to get leader cluster member address`.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `tests:` for `test/`, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit a package before the tests of another package that use it.
- Unit tests only where logic is pure, a fake HTTP server is enough, or a temporary Go module is. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`.

## Decisions this plan makes

The spec leaves these open, or says something the code can't do as written. Task 13 records each in SPEC.md.

1. **The interface that gives the engine the two power intents is `op.Power`,** not `module.Power` as SPEC 6.3 names it. An intent is an `op.Intent`, and `op` imports `module`.
2. **Poweroff's gate takes its leniency from the record.** SPEC 6.3 refuses unless every member is `Online`, and SPEC 5.6 says a gate has to pass on what its own operation already did. A first run refuses every member that isn't `Online`, a dead one included. A resume also passes a member whose power-off an earlier run of the operation began. The engine can't tell a gate that today, so Task 1 adds it: the record's log gets a line when a step's `Do` begins, and `Plan.Began` tells a plan which steps have one. The line is written at the start and not the end, since a run killed in the 15 minutes a member takes to go off would leave no outcome, and its resume would be refused for good once Incus counts the member `Offline`.
3. **Members are powered off one after the other, each off before the next is asked,** the database leader last. Each is a step whose `Done` is that nothing answers at its address, so a resume skips the ones that are off. A step has 15 minutes and so has the wait at the end: on the real cluster one member's API closed 2.5 minutes after it was asked, another's after 5.5, and the last to go were the slow ones. One at a time, the last member always shuts down without a quorum. It is also asked without one. Incus v7.8.0 serves `/os` during its start and its shutdown without the database, `cmd/incusd/daemon.go`, and Task 12 settles whether that holds here. If it doesn't, stop and report it, the fallback is in Task 12.
4. **A power-off keeps the list of apps before it stops the first,** in a step of its own without a `Done`. A list kept after the stops would be lost with a kill in between, and poweron would then start nothing. A list that is still there is one no power-on cleared, decision 21, and the step adds the running apps to it, so a power-off that was abandoned and run again keeps the apps its first run stopped. Each entry holds the instance's `last_used_at`, which Incus sets only when it starts an instance, `recordLastState` in `internal/server/instance/drivers/driver_common.go` at v7.8.0. An entry of the old list whose value differs from the instance's now is dropped: someone started that app since, and whether it runs is theirs to say. The two values are both Incus's own and are compared for equality, so the clocks of the workstation and the cluster don't matter.
5. **Poweron has one gate,** that the cluster is formed and its instances were read. Its plan is decided from the instance list, and a plan from a list that wasn't read would start nothing and call it done.
6. **`virga env start` decides whether to run poweron by asking each node's own Incus.** It runs poweron as soon as one node answers clustered, and skips it once every node has answered unclustered. Until then it waits, 15 minutes at most, since a clustered node answers only once the database has a quorum.
7. **`virga env stop --force` stops every machine through the host at once.** It is the way out of an environment whose cluster poweroff refuses.
8. **A real cluster none of whose addresses answers is observed from the earlier model:** its nodes at their addresses, no server and no members. Without that, a poweroff of a real cluster could never see its last wait hold. A first observation still fails as before.
9. **`empty` is the environment as `env create` makes it, and its snapshot stays named `empty`.** An environment has one. When its key no longer matches, the environment is deleted and created again under its name, with a new id, on the same pool and with the same Secure Boot setting, and a line says so with what changed.
10. **The lower two layers are built by `hosaka.cc/virga/env` and `hosaka.cc/virga/install`,** and everything those import. A declared layer is built by the modules that own its intents, the modules that take part in them, and the same for the two power operations, since every build ends with a power-off.
11. **A layer's data, by layer:** `empty` reads the topology without its `release` and its `modules`, and the host settings. `installed` reads the release. A declared layer reads the arguments of its intents and the topology section of each module that builds it.
12. **A package from a released module counts as its module:** one input per module, with the hash `go.sum` has for it. A manifest then holds about sixty inputs, not three hundred.
13. **A binary is released when its build info has a version for its main module** that isn't `(devel)` and doesn't end in `+dirty`, and a hash for every dependency. Its layers all take the whole binary as their code.
14. **A wanted release is the one `--release` or `VIRGA_RELEASE` names, else the environment's own.** A topology's `release` is read when an environment is created, as before. A rebuild on another release sets `user.virga.release` and builds from `installed` up.
15. **`--reuse-stale` applies to the layer that is asked for.** It restores the newest snapshot of that name. When there is none, the layer is built by key as always, and a stale layer below it is never built on.
16. **`virga env snapshot restore` and `virga env rebuild` leave the environment stopped** and name `virga env start`. `virga env create` and `harness.Start` end with it running.
17. **A named layer made by `virga env snapshot create` is keyed by its name and the key below.** The hash of the test package joins the key with `c.Snapshot` in phase 5.
18. **`harness.Start` reads `VIRGA_ENV`, `VIRGA_POOL`, `VIRGA_SECUREBOOT`, `VIRGA_RELEASE` and `VIRGA_REUSE_STALE`.** `virga test --reuse-stale` sets the last one in phase 7. `Bindings` is declared with no binding to put in it, those come with phase 5.
19. **Nothing in a virtual cluster is an app yet.** The probe's image comes with phase 5, so the stops and starts of apps are proven on fakes here, and Task 13 gives phase 5 the proof on a real instance.
20. **The list of lost nodes comes with the faults in phase 5,** and with it that a restore clears it and that `virga env start` leaves a lost node down.
21. **Poweron removes the kept list once its apps run,** in a last step. A second poweron then starts nothing. Without that, a poweron run to make sure after a power cut would start apps from an old list, the ones stopped on purpose since among them.
22. **Poweron waits for the infrastructure before the hooks' entries,** not after as SPEC 6.3 had it. linstor's hook needs its controller and ovn's its centrals, both infrastructure, and on the real cluster both came up after the other members. With the hooks first a slow controller would time out as a satellite that is offline. The hook is named for its moment, `InfrastructureRunning`. SPEC 6.3, 6.4 and 6.5 already say so.
23. **Poweron and the note step share one rule for an entry of the list,** `StoppedApp.counts`: it counts while its instance is still an app, is stopped and has the entry's `last_used_at`. Poweron starts the entries that count and names the others with the stopped instances it leaves alone. A start step picks its set once, when it begins, from what each instance says then. It doesn't pick again on a retry, since Incus records the last use partway through a start, and a try that fails after that has moved the value. A start step has no `Done`, so the record decides whether it ran, and one that runs again in a resume picks again. An app the earlier run started that stopped by itself is then named and left alone. With `--all-stopped` the list is every stopped app of the plan's model with its `last_used_at` there, so the same rule holds for it. The postcondition is that no entry still counts. It can't tell an app that stopped right after its start from one that was left alone, both are stopped with another `last_used_at`.

## Before the first system test

The same three things as the phases before, which the user has done on this workstation: the `virga` remote, `VIRGA_POOL` if an existing pool is used, and `VIRGA_SECUREBOOT=true`. Task 12 runs three nodes at once, needs about 12 GiB of free memory and the two newest stable releases in the release store. An executor asks when something is missing, it doesn't do it.

## Review Focus

1. **A layer half taken.** A kill between the first machine's snapshot and the manifest leaves some machines with the snapshot. A layer counts as there only when every machine and every drive volume has the snapshot and the project has the manifest. The next build replaces the leftovers, it doesn't fail on a name that exists. Tests in Tasks 5 and 9.
2. **A binary that can't tell its own code.** A development build run outside its source, a source tree without a `go` tool on the path, a build with `+dirty`. Every layer is stale with the reason, a restore is refused with exit code 2 and names `--reuse-stale`, a build is refused, and nothing crashes. Tests in Tasks 7 and 9.
3. **A restore under an operation.** The environment has an unfinished operation: the restore abandons it and says so. A live process of this host holds that operation: the restore is refused with exit code 2 before any machine is stopped. Tests in Task 9.
4. **A poweron whose list doesn't fit the cluster.** No list was kept, or a poweron that finished removed it: it starts nothing and says so. The list names an instance that is gone, or one that runs already: neither is an error, and neither is started. It names one that was started since the power-off and is stopped again: it is named and left alone, at the plan and again when its start step begins. A stopped app that isn't on the list is named in a note and left alone. Tests in Task 4.
5. **Stopping what is stopped, starting what runs.** `virga env stop` on a stopped environment, on one that isn't clustered, on one with a member already off. `virga env start` on a running one. Each does what is left to do and exits 0, and a second poweron starts nothing. A first poweroff with a member that is dead is refused, a resume passes the members it powered off itself. Tests in Tasks 3, 4 and 12.

---

## File structure

| File | Responsibility |
|---|---|
| `op/op.go` | `Power`, `PowerOf`, `OwnerOf` |
| `plan/plan.go` | `Began`, the steps an earlier run of the operation began |
| `runtime/operate.go`, `runtime/run.go` | a line in the record when a step begins, and a kept document removed |
| `module/observe.go` | a real cluster that stopped answering, from the earlier model |
| `incusos/power.go` | a node's power-off, the restart of its Incus, its journal, the release it boots next |
| `cluster/apps.go` | `Infrastructure`, which instances are apps, what the module keeps |
| `cluster/poweroff.go`, `cluster/poweron.go` | the two operations, their hooks and steps |
| `cluster/layers.go` | `Clustered` |
| `substrate/machine.go` | a machine's snapshot names, deleting one |
| `env/layers.go` | a snapshot on every machine, manifests, the layer the machines run from, kept documents put back |
| `layer/layer.go` | `Layer`, `Empty`, `Installed`, `New`, `Check`, `Find` |
| `layer/key.go` | `Input`, `Manifest`, `Data`, `Wanted`, `Named`, `Diff`, `Explain` |
| `layer/code.go` | `Hasher`: the code's inputs from `go list`, from the build info, or not at all |
| `runtime/run.go` | `SetTarget` |
| `runtime/power.go` | `StopEnv`, `StartEnv` |
| `runtime/layers.go` | `LayerStates`, `RestoreLayer`, `Ensure`, `SnapshotLayer`, `DeleteLayer`, `PruneLayers` |
| `cli/power.go` | `virga env start` and `stop` |
| `cli/snapshot.go` | `virga env rebuild` and `virga env snapshot` |
| `cli/env.go` | `virga env create --layer`, the layer in `virga env show` |
| `virga.go`, `cmd/virga/main.go` | `Setup.Layers` |
| `harness/harness.go` | `Start`, `Check`, `Eventually` |
| `test/hooked/hooked.go` | the power hooks and `Infrastructure` |
| `test/system/layers_test.go` | the phase's proof |

---

### Task 1: what the power operations need of the engine

**Files:**
- Modify: `op/op.go`, `module/observe.go`, `plan/plan.go`, `runtime/operate.go`, `runtime/run.go`, `runtime/record.go` (the comment of `Outcome.Outcome`)
- Test: `op/op_test.go`, `module/observe_test.go`, `plan/plan_test.go`, `runtime/operate_test.go`, `runtime/keep_test.go`

**Interfaces:**

```go
// package op

// Power is a module that powers a whole cluster off and on, which virga env stop and start run.
type Power interface {
	PowerOff() Intent
	PowerOn() Intent
}

// PowerOf is the first of modules that implements Power.
func PowerOf(modules []module.Module) (Power, bool)

// OwnerOf is the module among modules that owns d, and d's name as a record has it, "<module>.<operation>".
func OwnerOf(modules []module.Module, d Definition) (owner module.Module, name string, ok bool)

// package plan

// Began reports whether an earlier run of the operation began the step of that name. A first run began none.
func (p *Plan) Began(step string) bool

// SetBegan gives a resume's plan the steps its record has as begun, before the intent plans.
func (p *Plan) SetBegan(steps []string)

// in Action
Keep func(module string, doc any) error // replaces what the module keeps, a nil doc removes it
```

`OwnerOf` compares definitions with `==`, which holds for the one `*Operation[A]` a module lists.

In `runtime`:
- A step whose `Do` is about to run gets a line in the record's log first, `Outcome{Kind: "step", Name: <its name>, Outcome: "started"}`. A step that is done already gets none. A line that can't be written fails the step before its `Do`.
- `loadRecord` reads the steps that have such a line, and `Operate` gives them to the plan with `SetBegan` before the intent plans.
- `keep` with a nil `doc` saves a nil document, which both keepers remove.

In `observeCore`, when the target has `Entries`, none of them answered and `t.Earlier` isn't nil: the core is `t.given()` with every node of `t.Earlier.Nodes`, no `Server` and no `Members`, and no error. With `t.Earlier` nil the error stays as it is.

- [ ] **Step 1: Write the failing tests.**

```go
// op/op_test.go
func TestOwnerOf(t *testing.T) {
	// two modules, each an Owner of one operation named "go": OwnerOf gives the module that lists the definition and "<its name>.go".
	// a definition no module lists: ok is false.
}
func TestPowerOf(t *testing.T) // the first module with PowerOff and PowerOn, false when none has them

// module/observe_test.go
func TestObserveARealClusterThatWentDown(t *testing.T) {
	// fake.NewCluster(t, 2) as a formed cluster behind Entries. Observe is whole, with two members.
	// t.Earlier = that model. Stop both fakes. Observe again: no error, Server is nil, Members is empty,
	// and Nodes has the same two names at the same addresses.
}
func TestObserveARealClusterThatNeverAnswered(t *testing.T) {
	// Entries of two stopped fakes, Earlier nil: the error names the remote and "answers at none of its addresses".
}

// plan/plan_test.go
func TestBegan(t *testing.T) // a new plan began nothing. After SetBegan(["a"]): Began("a") holds, Began("b") doesn't.

// runtime/operate_test.go
func TestAResumeKnowsWhatBegan(t *testing.T) {
	// an operation of the steps a, b and c: a's Done holds from the start, b's Do fails with a final error.
	// First run: while it plans, Began is false for all three. It fails at b.
	// The record's log has "step a: skipped", "step b: started", "step b: failed", in that order, and nothing of c.
	// Resume: while it plans, Began("b") holds, Began("a") and Began("c") don't.
}

// runtime/keep_test.go
func TestKeepNilRemoves(t *testing.T) {
	// a step keeps a document for module "m" and a later step keeps nil: the keeper's Load has nothing for "m".
}
```

The tests of `runtime` that compare a whole log gain a `started` line before the outcome of each step that ran.

- [ ] **Step 2: Run `go test ./op/ ./module/ ./plan/ ./runtime/`.** Expected: FAIL, `OwnerOf`, `PowerOf` and `SetBegan` are undefined.
- [ ] **Step 3: Implement all of it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `op: Add the power interface and an operation's owner`, `module: Observe a real cluster that stopped answering from the earlier model`, `plan: Tell a resumed plan which steps began`, then `runtime: Log a step's start and remove a kept document`.

---

### Task 2: a node's power, through its IncusOS API

**Files:**
- Create: `incusos/power.go`
- Modify: `incusos/storage.go` (`readStorage` takes its client from `clientOf`)
- Test: `incusos/power_test.go`

**Interfaces:**

```go
// PowerOff asks node's IncusOS to power the machine off, POST /1.0/system/:poweroff.
func PowerOff(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error

// RestartIncus asks node's IncusOS to restart its Incus, POST /1.0/applications/incus/:restart.
func RestartIncus(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error

// Journal is the message of the last entries of unit's journal on node, in its current boot.
func Journal(ctx context.Context, a *plan.Action, c *model.Cluster, node, unit string, entries int) ([]string, error)

// BootsAnother is the release node boots at its next power-on, when it was read and isn't the one it runs.
func BootsAnother(c *model.Cluster, node string) (next string, ok bool)

// clientOf is a client for node's IncusOS API by the routes c gives it.
func clientOf(a *plan.Action, c *model.Cluster, node string) (*Client, error)
```

Each request goes through `Client.Do`, so an error status the node answered is marked `plan.Final` and a request that got no answer isn't. Neither request sends a body. IncusOS answers the restart of its primary application before it restarts it, a second later.

- [ ] **Step 1: Write the failing tests.** A fake node serves `/os/1.0` and the path under test, as `incusos/storage_test.go` sets its fakes up.

```go
func TestPowerOff(t *testing.T) {
	// the fake got exactly one POST /os/1.0/system/:poweroff, after a GET /os/1.0.
	// With the fake answering 500 "boom": the error contains "boom" and plan.IsFinal holds.
	// With the fake stopped: an error that plan.IsFinal fails for.
}
func TestRestartIncus(t *testing.T) // exactly one POST /os/1.0/applications/incus/:restart
func TestJournalOfANode(t *testing.T) {
	// GET /os/1.0/debug/log with unit=incus, boot=0 and entries=50 answers two entries: their MESSAGE fields, in order.
}
func TestBootsAnother(t *testing.T) {
	// Release "A", NextRelease "B": "B", true.   NextRelease "A" or "": false.   A node that wasn't read: false.
}
```

- [ ] **Step 2: Run `go test ./incusos/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `incusos/power.go`,** and use `clientOf` in `readStorage`.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `incusos: Power a node off, restart its Incus and read its journal`.

---

### Task 3: `virga cluster poweroff`

**Files:**
- Create: `cluster/apps.go`, `cluster/poweroff.go`
- Modify: `cluster/state.go` (`Instance.LastUsed`, `Kept`, `StoppedApp`, `State.Kept`), `cluster/module.go` (`Observe` reads what it kept and each instance's `last_used_at`), `cluster/checks.go` (`Off`)
- Test: `cluster/apps_test.go`, `cluster/poweroff_test.go`, `cluster/module_test.go`

**Interfaces:**
- Consumes: `incusos.PowerOff`, `incusos.BootsAnother`, and from `cluster/join.go` `reach`, `answered`, `onlineMembers`.

```go
// cluster/state.go

// in Instance, last_used_at, which Incus sets when it starts the instance:
LastUsed time.Time `json:"last_used"`

// StoppedApp is an app a power-off stopped, with its LastUsed when the power-off noted it.
type StoppedApp struct {
	Project  string    `json:"project"`
	Name     string    `json:"name"`
	LastUsed time.Time `json:"last_used"`
}

// Kept is what the module keeps: the apps a power-off stopped that no power-on has started yet.
type Kept struct {
	Stopped []StoppedApp `json:"stopped"`
}

// in State, nil when no list is kept:
Kept *Kept `json:"kept,omitempty"`

// cluster/apps.go

// Infrastructure is a module that names the instances the cluster depends on.
type Infrastructure interface {
	Infrastructure(c *model.Cluster) []Instance
}

// apps are c's instances that no module of p names as infrastructure, by project and name.
func apps(p *plan.Plan, c *model.Cluster) []Instance

// counts reports whether the entry still stands for an app a power-off stopped. i is the app of its project and name, nil when there is none, and the entry counts while i is Stopped and has its LastUsed, by time.Time.Equal.
func (e StoppedApp) counts(i *Instance) bool

// cluster/checks.go

// Off holds when nothing answers at node's address.
func Off(node string) model.Check

// cluster/poweroff.go

// offDeadline is how long a member has to go off once it is asked, and all of them at the end. Tests shorten it.
var offDeadline = 15 * time.Minute

// PowerOffArgs are the arguments of virga cluster poweroff, of which it has none.
type PowerOffArgs struct{}

// PowerOffer is a module that takes part in a power-off.
type PowerOffer interface {
	// AppsStopped adds what the module does once the apps have stopped, before any member is powered off.
	AppsStopped(p *plan.Plan, c *model.Cluster, a PowerOffArgs)
}

// PowerOff stops the apps and powers off every member.
var PowerOff = op.New(op.Spec[PowerOffArgs]{
	Name:     "poweroff",
	Summary:  "Stop the apps and power off every member",
	Examples: []string{"virga cluster poweroff", "virga cluster poweroff --dry-run"},
	// Description, Plan and TakesPart
})
```

The plan of `poweroff`, in order. `M` is a member, `P` a stop priority.

| Gate | Holds when |
|---|---|
| `a cluster to power off` | the model has a `Server`, or nothing answers at any node's address. Otherwise: `no cluster is formed. virga env stop stops nodes that aren't clustered` |
| `every member is online` | each member is `Online`, or `p.Began("power off <M>")` holds, decision 2. Otherwise it names each member with its status and message |
| `the cluster's instances were read` | the part's `Unread` is empty, or the model has no `Server` |

A note per member that `incusos.BootsAnother` reports: `<M> runs <release> and boots <next> at its next power-on`.

| Entries, in order | `Do` | `Done` |
|---|---|---|
| step `note the running apps` | keeps `Kept{Stopped: ...}` under the module's name with `a.Keep`, by project and name: every app of the plan's model whose status isn't `Stopped`, with its `LastUsed`, and each entry of the list the plan's model has in `State.Kept` that `counts` for its app there. The other entries are dropped, decision 4. It says how many run, how many it kept from an earlier power-off's list and how many of that list it dropped | none |
| step `stop the apps of priority <P>`, one per `boot.stop.priority` among the running apps, the highest first | reaches the cluster at its online members. Each instance of the group, all at once: reads its state and leaves a stopped one, else `PUT /1.0/instances/<name>/state?project=<project>` with `action: stop` and `timeout` its `boot.host_shutdown_timeout`, 30 when unset or not a number, waits for the operation, and when that fails sends the same with `force: true` and says so | every instance of the group is `Stopped` in the model, or gone from it |
| each `PowerOffer`'s `AppsStopped` | | |
| step `power off <M>`, one per member, by name with the member whose roles have `database-leader` last, deadline `offDeadline` | `incusos.PowerOff` | `Off(M)` |
| wait `nothing answers at any member's address`, `offDeadline` | | `Off` of every member |

Postcondition: `no member answers`, the same check.

- A priority that isn't a number counts as 0. The stop step's deadline is its group's longest timeout and a minute.
- The members, the apps and their order come from the model the plan is built from. A resume plans from the recorded model, so the steps stay the same after members went down.
- `Observe` decodes the kept document into `State.Kept`. No document leaves it nil. It reads each instance's `LastUsedAt` into `LastUsed`.

- [ ] **Step 1: Write the failing tests.** `formed(nodes(3), ...)` is the fixture of `cluster/bootstrap_test.go`. `withInstances(c, ...)` adds instances to the cluster part.

```go
// cluster/apps_test.go
func TestApps(t *testing.T) {
	// instances default/a, default/ctl and infra/a. A module that names default/ctl as infrastructure: apps are default/a and infra/a.
	// No module implements Infrastructure: all three are apps.
}
func TestCounts(t *testing.T) {
	// an entry of default/a last used at t1.
	// no app (nil):                                   false
	// the app Running, last used at t1:               false
	// the app Stopped, last used at t2:               false
	// the app Stopped, last used at t1:               true, and with t1 in another zone too
}

// cluster/poweroff_test.go
func TestPowerOffPlan(t *testing.T) {
	// formed three nodes, node-2 the database-leader. Running apps: a (stop priority 10), b (0), c ("x"). d is Stopped.
	// Gates, in order: a cluster to power off, every member is online, the cluster's instances were read. All hold.
	// Entries, in order: note the running apps, stop the apps of priority 10, stop the apps of priority 0,
	//   power off node-1, power off node-3, power off node-2, nothing answers at any member's address.
	// Posts: no member answers. Validate is nil.
}
func TestPowerOffGates(t *testing.T) {
	// nodes(3), unformed, the nodes answering:     "a cluster to power off" fails, contains "virga env stop"
	// node-3 Offline and answering:                 "every member is online" fails, names node-3 and "Offline"
	// node-3 Offline and not answering:             fails the same way, a dead member isn't one it powered off
	// node-3 Evacuated:                             fails
	// the part Unread:                              "the cluster's instances were read" fails
}
func TestPowerOffGatesOnResume(t *testing.T) {
	// the plan is built from formed three nodes, all Online, and its gates run on a model with node-1 Offline and not answering.
	// SetBegan(["power off node-1"]):   every gate holds, and "power off node-1" is Done on that model.
	// SetBegan(["power off node-2"]):   "every member is online" fails and names node-1.
	// node-1 not answering with its status still Online, nothing begun: every gate holds.
	// a model with no Server and no node answering: every gate holds.
}
func TestPowerOffNotes(t *testing.T) {
	// node-2 with NextRelease "B" and Release "A": one note, which contains "node-2", "A" and "B".
}
func TestNoteTheRunningApps(t *testing.T) {
	// the step's Do: Keep got "cluster" and Kept{Stopped: [default/a, default/b, default/c]}, each with its instance's LastUsed,
	//   and Say got one line with "3".
	// With no app running: Keep got Kept with an empty list, not nil.
	// With State.Kept [a at t0, gone at t1, y at t1, z at t1] in the plan's model, where a runs and was last used at t3,
	//   y is Stopped and was last used at t2, z is Stopped and was last used at t1, and gone isn't an instance:
	//   Keep got [a at t3, b, c, z at t1]. The line says that 3 run, 1 is kept from an earlier list and 2 of that list are dropped.
	// The same with z's time in another zone for the same instant: z is kept.
}
func TestStopTheApps(t *testing.T) {
	// a fake member. default/a running with host_shutdown_timeout "5": one PUT /1.0/instances/a/state?project=default
	//   with {"action":"stop","timeout":5}.
	// The stop is a FailedOperation: a second PUT with "force":true, and Say got a line that names a.
	// The instance's state is Stopped: no PUT.
	// Done: holds when a is Stopped, holds when a is gone from the model, fails naming a when it is Running.
}
func TestPowerOffHook(t *testing.T) // a module with AppsStopped: its entries come after the stop steps and before "power off node-1"

// cluster/module_test.go
func TestObserveReadsWhatItKept(t *testing.T) {
	// kept {"stopped":[{"project":"default","name":"a","last_used":"2026-10-24T08:00:00Z"}]} is State.Kept with that time.
	// nil kept leaves it nil.
}
func TestObserveReadsLastUsed(t *testing.T) // the fake's instance has last_used_at 2026-10-24T08:00:00Z: its Instance.LastUsed is that instant
```

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `cluster/apps.go`, `cluster/poweroff.go`, `Off`, `Kept` and the observer's part.** `PowerOff` isn't in `Module.Operations` yet, Task 4 adds both operations at once.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. The recorded models still load, a recording without `kept` leaves it nil.
- [ ] **Step 5: Commit** `cluster: Add poweroff`.

---

### Task 4: `virga cluster poweron`, and both on the command line

**Files:**
- Create: `cluster/poweron.go`
- Modify: `cluster/module.go` (`Operations`, `PowerOff`, `PowerOn`), `test/hooked/hooked.go`
- Test: `cluster/poweron_test.go`, `cluster/hooks_test.go`, `cluster/recorded_test.go`

**Interfaces:**
- Consumes: `incusos.Journal`, `incusos.RestartIncus`, `apps`, `Kept`, `op.Power`.

```go
// PowerOnArgs are the arguments of virga cluster poweron.
type PowerOnArgs struct {
	AllStopped bool `flag:"all-stopped" help:"Start every stopped app, not only the ones the last power-off stopped"`
}

// PowerOner is a module that takes part in a power-on.
type PowerOner interface {
	// InfrastructureRunning adds what the module does once every infrastructure instance runs, before any app starts.
	InfrastructureRunning(p *plan.Plan, c *model.Cluster, a PowerOnArgs)
}

// PowerOn starts the apps once every member is back on.
var PowerOn = op.New(op.Spec[PowerOnArgs]{
	Name:     "poweron",
	Summary:  "Start the apps once every member is back on",
	Examples: []string{"virga cluster poweron", "virga cluster poweron --all-stopped"},
	// Description, Plan and TakesPart
})

// cluster/module.go
var _ op.Power = Module{}

func (Module) PowerOff() op.Intent // PowerOff.With(PowerOffArgs{})
func (Module) PowerOn() op.Intent  // PowerOn.With(PowerOnArgs{})
// Operations: Bootstrap, Join, PowerOff, PowerOn

// The deadlines of poweron, which tests shorten.
var (
	membersDeadline = 15 * time.Minute // every member online
	leaderStall     = 2 * time.Minute  // before the remedy
	infraDeadline   = 10 * time.Minute // every infrastructure instance running
	startDeadline   = 10 * time.Minute // a group of apps started
	startRetry      = 10 * time.Second // between tries of a start that failed
)
```

The plan of `poweron`, in order, decision 23. Its list is `L`: `State.Kept.Stopped`, or with `--all-stopped` every app of the plan's model that is `Stopped`, as an entry with its `LastUsed` there. `S` are the entries of `L` that `counts` holds for on the plan's model.

| Gate | Holds when |
|---|---|
| `the cluster is formed and its instances were read` | the model has a `Server` and the part's `Unread` is empty |

Notes:
- without `--all-stopped` and with `State.Kept` nil: `no list of apps a power-off stopped is kept, so none is started. --all-stopped starts every stopped app`
- for the apps that are `Stopped` and not in `S`, when there are any: `stopped and left alone: <project>/<name>, ...`, by project and name. One that `L` names gets `(started since the power-off)` after its name

| Entries, in order | `Do` | `Check` or `Done` |
|---|---|---|
| wait `every member is online`, `membersDeadline`, remedy `restart Incus where it lost the leader` after `leaderStall` | the remedy: for each member of the plan's model, `incusos.Journal` of unit `incus`, 50 entries. A member whose journal can't be read is passed over. One whose journal has `Failed to get leader cluster member address` gets `incusos.RestartIncus`, and a line says so | the model has a `Server` and every member is `Online` |
| wait `every infrastructure instance is running`, `infraDeadline` | | every instance each `Infrastructure` hook names on the live model is `Running`, and the part was read |
| each `PowerOner`'s `InfrastructureRunning` | | |
| step `start the apps of priority <P>`, one per `boot.autostart.priority` among `S`, the highest first | reaches the cluster at its online members. It picks its set once: it reads each entry of the group, `GET /1.0/instances/<name>?project=<project>`, and picks the ones that `counts` holds for, with the status and `last_used_at` it read. An entry it doesn't pick and that doesn't run gets a line, `left alone: <project>/<name>, it was started since the power-off` or `..., it is gone`. Each picked instance: `PUT /1.0/instances/<name>/state?project=<project>` with `action: start`, and waits for the operation. A start that fails is tried again every `startRetry`, the set staying as picked, until all have started or `startDeadline` has passed, then the last error of each is returned | none |
| step `clear the list of stopped apps`, when `State.Kept` isn't nil in the plan's model | `a.Keep` of the module's name with nil, decision 21 | none |

Postcondition: `no app of its list is left to start`. It fails for each entry of `S` that still `counts` on the model, naming it, and holds when `S` is empty.

`test/hooked` gains `cluster.PowerOffer` with the moment `apps stopped`, `cluster.PowerOner` with the moment `infrastructure running`, and a field `Infra []cluster.Instance` that its `Infrastructure` returns. Each implementation carries its `var _` line. `TakesPart` of `PowerOff` is `PowerOffer`, of `PowerOn` it is `PowerOner` or `Infrastructure`.

- [ ] **Step 1: Write the failing tests.**

```go
// cluster/poweron_test.go
func TestPowerOnPlan(t *testing.T) {
	// formed three nodes. Kept: a, b, gone, e and y, each with the LastUsed its instance has, but y with an earlier one.
	// Instances: a Stopped (autostart priority 5), b Stopped (0), c Stopped, e Running, y Stopped.
	// Entries: every member is online, every infrastructure instance is running,
	//   start the apps of priority 5, start the apps of priority 0, clear the list of stopped apps.
	// Notes: one, "stopped and left alone: default/c, default/y (started since the power-off)".
	// Nothing in the plan names "gone" or e. Posts: no app of its list is left to start.
	// The post fails naming a on the plan's model, and holds on one where a runs and b is Stopped with another LastUsed.
}
func TestPowerOnWithoutAList(t *testing.T) {
	// State.Kept nil: no start step, no step that clears the list, a note that contains "--all-stopped", and the postcondition holds.
	// State.Kept with an empty list: no start step, no such note, and the step that clears the list.
}
func TestPowerOnAllStopped(t *testing.T) // AllStopped with Kept nil: start steps that cover a, b, c and y, no note, and no step that clears the list
func TestClearTheList(t *testing.T)      // the step's Do: Keep got "cluster" and a nil document
func TestPowerOnGate(t *testing.T)       // unformed: the gate fails. Formed with the part Unread: it fails and contains the reason
func TestPowerOnLeavesInfrastructure(t *testing.T) {
	// a module names default/ctl, Stopped, as infrastructure, and Kept lists it: no step starts it,
	// and "every infrastructure instance is running" fails naming ctl until its status is Running.
}
func TestRestartWhereTheLeaderIsLost(t *testing.T) {
	// fakes for three members. node-2's incus journal has "Failed to get leader cluster member address: context deadline exceeded",
	// node-1's doesn't, node-3 is stopped. The remedy's Do: exactly one POST .../applications/incus/:restart, on node-2,
	// Say got a line that names node-2, and the error is nil.
}
func TestStartTheApps(t *testing.T) {
	// startRetry 10ms. The group is a and b, both entries with the last_used_at the fake serves, both Stopped there.
	// Both start: one PUT each, the error is nil, and the step has no Done.
	// a's first start is a FailedOperation "storage not ready" and the fake serves a later last_used_at for a from then on,
	//   its second start succeeds: two PUTs for a and one GET of a, the error is nil.
	// startDeadline 50ms and every start of a fails: the error contains "storage not ready" and names a.
}
func TestStartPicksWhenItBegins(t *testing.T) {
	// the plan's model has a, b, r and g Stopped with their entries' LastUsed. The fake serves a as it was,
	// b Stopped with a later last_used_at, r Running, and 404 for g.
	// The step's Do: one PUT, for a. Say got "left alone: default/b, it was started since the power-off"
	// and "left alone: default/g, it is gone", and no line for r. The error is nil.
}

// cluster/hooks_test.go
func TestPowerHooks(t *testing.T) {
	// modules [incusos, cluster, hooked b (After [a]), hooked a]. PowerOff's plan: "a apps stopped" before "b apps stopped",
	// both before "power off node-1". PowerOn's plan, with one app to start: "a infrastructure running" before "b infrastructure running",
	// both after the wait "every infrastructure instance is running" and before the first start step.
	// PowerOff and PowerOn take hooked.Module, neither takes incusos.Module.
}

// cluster/recorded_test.go
func TestPowerOnRecordedModels(t *testing.T) {
	// clustered.json, PowerOff: every gate holds, the last "power off" step is the member whose roles have database-leader,
	//   no step with a Done is Done, Validate is nil.
	// clustered.json, PowerOn: the gate holds, "every member is online" holds, no start step, one note with "--all-stopped".
	// three-installed.json, PowerOff: "a cluster to power off" fails. PowerOn: its gate fails.
}
```

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `cluster/poweron.go` and the module's part,** then the hooks in `test/hooked/hooked.go`.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga cluster --help` lists `poweroff` and `poweron`, and `go run ./cmd/virga cluster poweron --help` shows `--all-stopped`.
- [ ] **Step 5: Commit** `cluster: Add poweron`, `tests: Take part in the power operations`, then `cluster: Test the power operations' hooks and their plans on recorded models`.

---

### Task 5: a layer in an environment

**Files:**
- Modify: `substrate/machine.go`
- Create: `env/layers.go`
- Test: `env/layers_test.go`, `test/system/env_test.go`

**Interfaces:**

```go
// package substrate

// Snapshots are the names of the snapshots the machine and each of its drive volumes all have.
func (m *Machine) Snapshots() ([]string, error)

// DeleteSnapshot deletes the snapshot of the machine and of each of its drive volumes. A missing one is fine.
func (m *Machine) DeleteSnapshot(name string) error

// package env

// LayerRef names a layer's snapshot by the layer's name and its key.
type LayerRef struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// SnapshotName is the snapshot of a layer: "empty" for the empty layer, else the name and the first 12 characters of the key.
func SnapshotName(ref LayerRef) string

// Snapshot snapshots every machine under name, all at once. A snapshot of that name some machine already has is replaced.
func (e *Env) Snapshot(name string) error

// Restore stops every machine by force and brings each back to the snapshot name, all at once.
func (e *Env) Restore(name string) error

// Snapshots are the names of the snapshots every machine has.
func (e *Env) Snapshots() ([]string, error)

// DeleteSnapshot deletes the snapshot name of every machine.
func (e *Env) DeleteSnapshot(name string) error

// Manifests are the documents under user.virga.manifest.<layer>.<key>.
func (e *Env) Manifests() (map[LayerRef]json.RawMessage, error)

// SetManifest writes a layer's manifest. A nil one removes it.
func (e *Env) SetManifest(ref LayerRef, doc json.RawMessage) error

// Layer is the layer the machines run from, user.virga.layer, the zero value when none is set.
func (e *Env) Layer() (LayerRef, error)

// SetLayer sets the layer the machines run from.
func (e *Env) SetLayer(ref LayerRef) error

// SetKept replaces what every module keeps with docs, removing the documents of modules docs lacks.
func (e *Env) SetKept(docs map[string]json.RawMessage) error

// SetRelease pins the environment to another release, user.virga.release.
func (e *Env) SetRelease(version string) error

// Running are the nodes whose machines run.
func (e *Env) Running() ([]string, error)
```

`env` doesn't import `layer`. A manifest is a document to it, so an edit to `layer` leaves `empty`'s key alone. A layer's name has no dot, which Task 6's `Check` sees to, so a manifest's key is split at its last dot.

- [ ] **Step 1: Write the failing tests.**

```go
// env/layers_test.go
func TestSnapshotName(t *testing.T) {
	// {clustered, "0123456789abcdef..."} is "clustered-0123456789ab". {empty, anything} is "empty".
}
func TestManifestKey(t *testing.T) {
	// the key of {clustered, k} is "user.virga.manifest.clustered.<k>", and reading it back gives the same ref.
	// "user.virga.manifest.x" and "user.virga.kept.incusos" are no manifest's key.
}

// test/system/env_test.go
func TestEnvLayers(t *testing.T) {
	// an environment of one node with a data drive, created and never started.
	// Snapshots: [empty].
	// Snapshot("a-0123456789ab"): Snapshots has it. Snapshot of the same name again: no error.
	// Behind the substrate's back, delete that snapshot of the drive's volume: Snapshots no longer has it.
	//   Snapshot("a-0123456789ab") again: no error, and Snapshots has it.
	// DeleteSnapshot: it is gone from the machine and from the volume, read through the raw client. Deleting it again: no error.
	// SetManifest({a, k}, doc), Manifests: one entry, the same bytes. SetManifest({a, k}, nil): none.
	// SetLayer({a, k}), Layer: the same ref. A new environment's Layer is the zero value.
	// SetKept({"x": doc}) after the keeper saved "y": Keeper().Load has x and no y.
	// SetRelease("1"): env.Open reads Release "1".
	// Running: none. Restore("empty"): no error.
}
```

- [ ] **Step 2: Run `go test ./env/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement both files.** `Machine.Snapshots` reads `GET /1.0/instances/<name>/snapshots` and each drive volume's snapshots, and returns the names all of them have.
- [ ] **Step 4: Run `just test`, `just fmt && just check`, then `just system -run 'TestEnvLayers|TestEnvCreateOpenDelete|TestMachine'`.** Expected: PASS.
- [ ] **Step 5: Commit** `substrate: List and delete a machine's snapshots`, `env: Keep layers as snapshots with their manifests`, then `tests: Add the system test for an environment's layers`.

---

### Task 6: layers and their keys

**Files:**
- Create: `layer/layer.go`, `layer/key.go`
- Test: `layer/layer_test.go`, `layer/key_test.go`

**Interfaces:**
- Consumes: `op.Intent`, `op.OwnerOf`, `op.PowerOf`.

```go
// Package layer declares the layers of a virtual cluster and computes their keys.
package layer

// Layer is the state of a whole virtual cluster at one point of its build.
type Layer struct{ /* name, the layer below, the intents that build it */ }

// The engine's layers.
var (
	Empty     = Layer{ /* "empty" */ }
	Installed = Layer{ /* "installed", on Empty */ }
)

// New declares a layer: its name, the layer below it and the intents that build it, in order.
func New(name string, below Layer, intents ...op.Intent) Layer

func (l Layer) Name() string
func (l Layer) Below() (Layer, bool) // false for Empty
func (l Layer) Intents() []op.Intent
func (l Layer) Chain() []Layer       // Empty first, l last

// Check refuses a layer the binary can't build: a name twice, one of the engine's names, a name that isn't lower-case letters, digits and hyphens starting with a letter, a layer with no intent, an intent no module owns, and a layer below that isn't the engine's or one of layers.
func Check(layers []Layer, modules []module.Module) error

// Find is the layer of that name among the engine's and layers.
func Find(layers []Layer, name string) (Layer, bool)

// Input is one thing a layer's key is made of, with its own hash.
type Input struct {
	Name string `json:"name"` // "the release", "package hosaka.cc/virga/cluster"
	Hash string `json:"hash"`
}

// Manifest is a layer's key with every input that made it, and what the modules kept when its snapshot was taken.
type Manifest struct {
	Layer    string                     `json:"layer"`
	Key      string                     `json:"key"`
	Below    string                     `json:"below,omitempty"` // "" for empty
	BelowKey string                     `json:"below_key,omitempty"`
	Inputs   []Input                    `json:"inputs"`
	Kept     map[string]json.RawMessage `json:"kept,omitempty"`
	Taken    time.Time                  `json:"taken"`
}

// Data is what an environment's layers read.
type Data struct {
	Topology *topology.Topology
	Release  string
	Host     any // the host settings, hashed as their JSON
}

// Coder hashes the code that builds a layer. *Hasher is the one a binary uses.
type Coder interface {
	// Code is one input per thing the packages roots and everything they import are made of.
	Code(roots []string) ([]Input, error)
}

// ErrUnknownCode means the binary can't tell what code it was built from.
var ErrUnknownCode = errors.New("this binary can't tell what code it was built from")

// Wanted is the manifest of each layer of l's chain as this binary and d give it, Empty's first, with Kept and Taken unset. When code fails with ErrUnknownCode every Key is "" and the error is returned with the manifests.
func Wanted(l Layer, d Data, modules []module.Module, code Coder) ([]Manifest, error)

// Named is the manifest of a named layer on below: its key is of its name and below's key.
func Named(name string, below Manifest) Manifest

// Diff is what differs between a stored manifest and the wanted one of the same layer, one phrase per input.
func Diff(stored, wanted Manifest) []string

// Explain is what changed since the chain's snapshots were taken: Diff of each layer of wanted against the manifest stored gives for it, the lowest layer first, each phrase once.
func Explain(wanted []Manifest, stored func(layer string) (Manifest, bool)) []string
```

The key is the hex SHA-256 of the layer's name, the key below and each input's name and hash, in order. The inputs of a layer, in this order:

| Layer | Data | Roots of its code |
|---|---|---|
| `empty` | `the topology`: the YAML of the topology with `Release` empty and `Modules` nil. `the host settings`: the JSON of `Data.Host`. | `hosaka.cc/virga/env` |
| `installed` | `the release` | `hosaka.cc/virga/install` |
| a declared layer | `the arguments of <module>.<operation>` per intent, its `JSON()`. `the section of module <name>` per module that builds it and has one, the JSON of the section. | the package of each module that builds it: `reflect.TypeOf(m).PkgPath()` |

The modules that build a declared layer are, in module order: the owner of each of its intents, each module `TakesPart` holds for with one of those definitions, and the same for `PowerOff()` and `PowerOn()` of the module `op.PowerOf` gives, when there is one. The code's inputs follow the data's, sorted by name.

`Diff`'s phrases: `<name> changed`, `<name> is new`, `<name> is gone`, and `the layer below changed` when only `BelowKey` differs. `Explain` leaves `the layer below changed` out when a lower layer already gave a phrase, and says `layer <name> was never built` for a layer `stored` has nothing for.

- [ ] **Step 1: Write the failing tests.** `fakeCoder` returns one input per root, `package <root>` with a hash the test sets, and can return `ErrUnknownCode`. The tests' modules own operations made with `op.New`.

```go
// layer/layer_test.go
func TestChain(t *testing.T) // New("clustered", Installed, i).Chain() names empty, installed, clustered. Empty.Below() is false.
func TestCheck(t *testing.T) {
	// refused, each naming the layer: two named "clustered", one named "installed", "Has.Dot", "9lives", no intent,
	// an intent of an operation no module owns, a layer on New("other", ...) that isn't in the list.
	// accepted: clustered on Installed and platform on clustered, both listed.
}
func TestFind(t *testing.T) // empty and installed are found with no layers given, clustered when listed, "nope" isn't

// layer/key_test.go
func TestWantedChain(t *testing.T) {
	// clustered = New("clustered", Installed, bootstrap.With(args)), modules [m (owns bootstrap and has a topology section), h (takes part), x].
	// Three manifests: empty, installed, clustered. Each BelowKey is the Key of the one before, empty's is "".
	// empty's input names: the topology, the host settings, package hosaka.cc/virga/env.
	// installed's: the release, package hosaka.cc/virga/install.
	// clustered's: the arguments of m.bootstrap, the section of module m, then the packages of m and h. Nothing of x.
}
func TestKeyChangesWithEachInput(t *testing.T) {
	// another release:            installed's and clustered's keys change, empty's doesn't.
	// another node count:         all three change.
	// another section of m:       clustered's alone.
	// another topology release:   none changes.
	// other arguments:            clustered's alone.
	// another hash of h's package: clustered's alone.     of hosaka.cc/virga/install: installed's and clustered's.
	// the same inputs twice:      the same keys.
}
func TestWantedIncludesThePowerModule(t *testing.T) {
	// modules [m, p (implements op.Power), q (takes part in p's poweroff)]: clustered's inputs have the packages of m, p and q.
}
func TestWantedWithUnknownCode(t *testing.T) {
	// the coder returns ErrUnknownCode: errors.Is holds, three manifests come back, and every Key is "".
}
func TestNamed(t *testing.T) // Layer is the name, Below and BelowKey are below's, and another below key gives another key
func TestDiff(t *testing.T) {
	// one hash differs: ["package hosaka.cc/virga/cluster changed"]. An input only in wanted: "... is new". Only in stored: "... is gone".
	// equal inputs and another BelowKey: ["the layer below changed"]. Equal manifests: nothing.
}
func TestExplain(t *testing.T) {
	// stored differs from wanted in installed's release: ["the release changed"], and not "the layer below changed" for clustered.
	// stored has no clustered: the phrases end with "layer clustered was never built".
}
```

- [ ] **Step 2: Run `go test ./layer/`.** Expected: FAIL, the package doesn't exist.
- [ ] **Step 3: Implement `layer/layer.go` and `layer/key.go`.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `layer: Declare layers and compute their keys`.

---

### Task 7: hashing the code

**Files:**
- Create: `layer/code.go`
- Test: `layer/code_test.go`

**Interfaces:**

```go
// Hasher hashes the code the running binary was built from.
type Hasher struct{ /* the directory, how it hashes, and why it can't */ }

// NewHasher decides how this binary's code is hashed: with go list when dir, the working directory when "", is inside its main module's source and a go tool is on the path, from its build info when it is a released binary, or not at all.
func NewHasher(dir string) *Hasher

// Code is one input per package of local source, one per released module and one for the Go version, for roots and everything they import. A binary that can't tell fails with ErrUnknownCode and the reason.
func (h *Hasher) Code(roots []string) ([]Input, error)

// newHasher is NewHasher with the build info and the go tool's path given, for tests.
func newHasher(dir string, info *debug.BuildInfo, goTool string) *Hasher
```

**In a source tree:** `go list -m -f '{{.Path}}'` run in the directory gives the path of `info.Main`. Then `Code` runs `go list -deps -json=ImportPath,Dir,Standard,Module,GoFiles,CgoFiles,CFiles,CXXFiles,HFiles,SFiles,SysoFiles,EmbedFiles` with the roots, in the directory.

| Package | Input | Hash |
|---|---|---|
| `Standard` | `the Go version`, once | `runtime.Version()` |
| its module is `Main`, or replaced by a directory | `package <import path>` | SHA-256 over its files in name order, each as its name, a zero byte, its content |
| any other | `module <path>@<version>`, once per module | the module's `Sum`, its replacement's when it is replaced by a version. No `Sum` is an error that names the module |

Test files aren't in those lists, so they aren't hashed.

**A released binary,** decision 13: the roots are ignored. The inputs are `module <main path>@<main version>` with the version as its hash, `module <path>@<version>` with its `Sum` per dependency, and `the Go version`.

**Otherwise** `Code` fails with `ErrUnknownCode` wrapped with the reason, one of: `it is a development build run outside its source`, `it was built from a tree with changes that weren't committed`, `its source is here and no go tool is on the path`.

- [ ] **Step 1: Write the failing tests.** `tree(t)` writes a module `example.test/m` to `t.TempDir()`: package `a` imports `b` and embeds `a/data.txt`, `a/a_test.go` is a test, `c` is imported by nothing. `devel` is a build info whose main module is `example.test/m` at `(devel)`. The tests skip when `exec.LookPath("go")` fails.

```go
func TestCodeOfLocalPackages(t *testing.T) {
	// Code(["example.test/m/a"]): package example.test/m/a, package example.test/m/b and the Go version. Nothing of c.
}
func TestCodeSeesAComment(t *testing.T) {
	// "// a comment" appended to b/b.go: b's hash changes, a's stays.
}
func TestCodeIgnoresTests(t *testing.T)        // a line appended to a/a_test.go, and a new a/b_test.go: the same inputs
func TestCodeSeesEmbeddedFiles(t *testing.T)   // a/data.txt changed: a's hash changes
func TestCodeOfAReleasedModule(t *testing.T) {
	// the tree requires golang.org/x/sync at the version and with the two go.sum lines of this repository's, and a imports errgroup.
	// GOFLAGS=-mod=mod and GOPROXY=off for the test. One input "module golang.org/x/sync@<version>" whose hash is the h1: of go.sum,
	// and no "package golang.org/x/sync/errgroup".
}
func TestCodeOfAReleasedBinary(t *testing.T) {
	// dir is an empty directory. info: main example.test/m at v1.2.3, deps x at v1.0.0 with a Sum.
	// Code(anything): module example.test/m@v1.2.3, module x@v1.0.0 and the Go version.
}
func TestUnknownCode(t *testing.T) {
	// an empty directory and devel:                         ErrUnknownCode, contains "outside its source"
	// an empty directory and main at v1.2.3+dirty:           ErrUnknownCode, contains "weren't committed"
	// the tree, devel and a goTool that doesn't exist:       ErrUnknownCode, contains "no go tool"
	// an empty directory, main at v1.2.3, a dep without Sum: ErrUnknownCode
}
```

- [ ] **Step 2: Run `go test ./layer/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `layer/code.go`.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Check it on Virga itself.** Write this to `layer/probe_test.go`, run `go test ./layer/ -run TestProbe -v` from the repository's root, and delete the file. Expected: `package hosaka.cc/virga/cluster` and `package hosaka.cc/virga/incusos` among some sixty lines, none of them a `package` outside `hosaka.cc/virga`.

```go
package layer

import "testing"

func TestProbe(t *testing.T) {
	inputs, err := NewHasher("").Code([]string{"hosaka.cc/virga/cluster"})
	if err != nil {
		t.Fatal(err)
	}

	for _, in := range inputs {
		t.Log(in.Name)
	}
}
```

- [ ] **Step 6: Commit** `layer: Hash the code that builds a layer`.

---

### Task 8: stopping and starting an environment

**Files:**
- Create: `runtime/power.go`
- Modify: `runtime/run.go` (`SetTarget`)
- Test: `runtime/power_test.go`, `runtime/run_test.go`

**Interfaces:**
- Consumes: `op.PowerOf`, `op.OwnerOf`, `Run.Operate`, `Run.Observe`, `Run.Diagnose`, `env.Env.Running`, `install.Ready`.

```go
// SetTarget gives a run that started without a target the cluster it works on, once, before its first observation.
func (r *Run) SetTarget(t *module.Target, machine func(node string) Machine)

// StopEnv powers the environment's cluster off when one is formed, then stops every machine that still runs through the host. With force it stops every machine at once and runs no operation.
func (r *Run) StopEnv(ctx context.Context, e *env.Env, force bool) error

// StartEnv starts every machine that doesn't run, powers the cluster on when one is formed, and waits until every node is ready.
func (r *Run) StartEnv(ctx context.Context, e *env.Env) error

// formed waits until one node's own Incus answers clustered, true, or every node's answers unclustered, false.
func formed(ctx context.Context, t *module.Target, deadline time.Duration) (bool, error)

// The bounds of stopping and starting, which tests shorten.
var (
	stopGrace      = 2 * time.Minute  // a machine's shutdown before it is stopped by force
	formedDeadline = 15 * time.Minute // until the nodes say whether they are a cluster
)
```

`runtime.Start` sets a target's `Wrap` through `SetTarget`. A second `SetTarget` panics, as does one after an observation.

**`StopEnv`:**
1. No machine runs: it says `env <name>: already stopped` and returns.
2. Without `force`: it observes. When the model has a `Server` and a module implements `op.Power`, it runs that module's `PowerOff()` with `Operate`, under the name `OwnerOf` gives. A refusal or a failure is returned as it is.
3. Every machine that runs is stopped through the host, all at once: `Machine.Stop(stopGrace)`, or `Stop(0)` with `force`. A member that was powered off is stopped already, or on its way.
4. It says `env <name>: stopped`.

**`StartEnv`:**
1. Every machine that doesn't run is started, all at once.
2. `formed`, within `formedDeadline`. It asks each node of the target with `Target.Incus` and `IsClustered`, every 10 seconds. A deadline that passes prints the diagnosis of `Target.Known()` and fails with an error that names `virga env stop --force`.
3. When a cluster is formed and a module implements `op.Power`, it runs `PowerOn()` with `Operate`.
4. `install.Ready` for every node, all at once.
5. It says `env <name>: started`.

Its lines are events of kind `env`.

- [ ] **Step 1: Write the failing tests.**

```go
// runtime/power_test.go
func TestFormed(t *testing.T) {
	// two fakes that answer GET /1.0 unclustered:                      false, nil
	// one fake unclustered and one fake.Stalled address, deadline 1s:  an error that errors.Is ErrTimeout, after one or more tries
	// one fake clustered and one stopped:                              true, nil
	// both stopped, then one starts answering clustered at the second try, interval 10ms: true, nil
}

// runtime/run_test.go
func TestSetTarget(t *testing.T) {
	// a run started with no target, then SetTarget: Observe works, and the fake's requests are in the run's log.
	// a second SetTarget panics.
}
```

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `SetTarget`, `formed`, `StopEnv` and `StartEnv`.** The two that take an environment are proven by Task 12.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. The lint that keeps modules out of the engine still passes: `runtime` reaches the power operations through `op.Power` alone.
- [ ] **Step 5: Commit** `runtime: Stop and start an environment through the power operations`.

---

### Task 9: restoring a layer by its key, or building it

**Files:**
- Create: `runtime/layers.go`
- Test: `runtime/layers_test.go`

**Interfaces:**
- Consumes: Task 5's `env` methods, Task 6's `layer.Wanted`, `Named`, `Explain`, `Find`, Task 8's `StopEnv`, `StartEnv` and `SetTarget`, `install.Nodes`, `env.Create`, `env.Delete`, `Records.Unfinished`, `Records.Abandon`.

```go
// Layers is what an environment's layers are judged and built with.
type Layers struct {
	Known    []layer.Layer      // the setup's
	Topology *topology.Topology // the setup's, which empty's key is judged by
	Release  string             // the wanted release, "" for the environment's own
	Store    *release.Store     // for a build of installed
	Code     layer.Coder
}

// LayerState is one snapshot of an environment's layers, or a layer the binary knows that has none.
type LayerState struct {
	Layer   string    `json:"layer"`
	Key     string    `json:"key"` // "" when the layer was never built
	Below   string    `json:"below"`
	Taken   time.Time `json:"taken"`
	Current bool      `json:"current"` // its key is the one this binary gives the layer
	Running bool      `json:"running"` // the machines run from it
	Changed []string  `json:"changed"` // what changed since it was taken, when it isn't current
}

// LayerStates are the environment's snapshots, each layer of Known first in chain order, then the named ones by name.
func (r *Run) LayerStates(e *env.Env, l Layers) ([]LayerState, error)

// RestoreLayer stops the environment by force and brings it back to the snapshot of the layer whose key matches. With reuseStale it takes the newest of that name whatever its key, and says what changed.
func (r *Run) RestoreLayer(ctx context.Context, e *env.Env, l Layers, name string, reuseStale bool) error

// SnapshotLayer stops the environment and keeps it as the named layer on the layer it runs from.
func (r *Run) SnapshotLayer(ctx context.Context, e *env.Env, l Layers, name string) error

// DeleteLayer deletes the snapshots of the layer and their manifests, the one of key or with "" all of them, and is what it deleted.
func (r *Run) DeleteLayer(e *env.Env, name, key string) ([]env.LayerRef, error)

// PruneLayers deletes every snapshot that isn't current, and is what it deleted.
func (r *Run) PruneLayers(e *env.Env, l Layers) ([]env.LayerRef, error)

// Want is the environment a command or a test asks for.
type Want struct {
	Name       string
	Settings   env.Settings // a new environment's host settings
	Layer      string
	Rebuild    bool   // build Layer even when its key matches
	ReuseStale bool   // restore the newest snapshot of Layer whatever its key
	Command    string // the lock's holder
	Layers
}

// Ensure is the environment at the layer, stopped and locked for Command: created when the host has none, deleted and created again when its empty layer is stale, and the layer restored by its key or built from the highest layer below whose key matches. It sets the run's target.
func (r *Run) Ensure(ctx context.Context, h *substrate.Host, w Want) (*env.Env, error)

// route is how an environment gets to a layer.
type route struct {
	recreate bool             // no snapshot of the chain matches, empty's included
	restore  *layer.Manifest  // the stored manifest to restore, nil with recreate
	stale    []string         // what changed, when restore is a stale snapshot that is reused
	build    []layer.Manifest // the wanted manifests to build above it, lowest first
}

// routeTo decides how to get to the last of wanted, a chain from empty up, given the stored manifests whose snapshots are whole.
func routeTo(wanted, stored []layer.Manifest, rebuild, reuseStale bool) route

// whole are the manifests whose snapshot every machine has.
func whole(manifests map[env.LayerRef]json.RawMessage, snapshots []string) ([]layer.Manifest, error)

// current reports whether a stored manifest is the one this binary gives its layer: a known layer's by its wanted key, a named one's when the manifest below it is current.
func current(m layer.Manifest, stored []layer.Manifest, wanted map[string]string) bool

// abandonUnfinished gives up the unfinished operation of cluster, when it has one, and says so. It refuses one a live process of this host holds.
func (r *Run) abandonUnfinished(cluster string) error
```

**The data the keys are made of:** `Layers.Topology`, the environment's host settings, and the release, which is `Layers.Release` resolved with `Store.Resolve` when it isn't empty, else the environment's own. For an environment that doesn't exist yet the settings are `Want.Settings` with the pool `EnsurePool` gave, and the release is `Store.Resolve` of `Layers.Release`, else of the topology's.

**`routeTo`:**
1. With `reuseStale` and without `rebuild`: when no stored manifest has the last layer's wanted key and some have its name, `restore` is the newest of them by `Taken`, `stale` is `layer.Explain` against it, and nothing is built.
2. Otherwise it takes the highest layer of the chain that has a stored manifest of its wanted key, starting below the last layer with `rebuild`. `restore` is that manifest and `build` is every layer above it. When no layer has one, `recreate` is set and `build` is every layer above `empty`.

A wanted key of `""` matches nothing.

**`Ensure`:**
1. It opens the environment and takes its lock, saying whose dead lock it took over. An environment that doesn't exist is created in step 4.
2. `layer.Wanted` for `Want.Layer`. With `ErrUnknownCode` it goes on only when rule 1 of `routeTo` applies. Otherwise it refuses: `<the error>, so it can't key a layer. Run it from its source tree, or restore a snapshot with --reuse-stale`.
3. `routeTo`.
4. With `recreate`: for an environment that exists it says `env <name>: its empty layer is stale, <what changed>. Deleting it and creating it again`, abandons its unfinished operation and deletes it. Then `env.Create` with `Command`, on the old environment's settings when there was one, and `empty`'s manifest and `user.virga.layer` are written.
5. `SetTarget` with `ForEnv` and the environment's machines.
6. With `restore`: `abandonUnfinished`, then `Env.Restore`, `Env.SetKept` with the manifest's `Kept`, `Env.SetLayer`. It says `layer <name>: restored, key <first 12>`, or `layer <name>: stale, reused: <what changed>`.
7. Each layer of `build`, in order, saying `layer <name>: building` before and `layer <name>: built, key <first 12>` after:
   - **`installed`:** `Env.SetRelease` when the wanted release isn't the environment's, `install.Nodes` with the run's lines of kind `install` and its transport, then every machine stopped with `stopGrace`.
   - **a declared layer:** `StartEnv`, each intent with `Operate` under the name `OwnerOf` gives, `StopEnv`.
   - then `Env.Snapshot`, the manifest with what the environment's keeper loads as `Kept` and the time as `Taken`, `Env.SetManifest` and `Env.SetLayer`.

A build that fails leaves the environment as the failure left it, locked by the caller, and its error names the layer.

**`RestoreLayer`** refuses with `ErrRefused` and changes nothing when: the layer has no whole snapshot, naming `virga env rebuild <name>` for a known layer. Its snapshot is stale and `reuseStale` isn't set: `layer <name> is stale: <what changed>. Restore it anyway with --reuse-stale, or build it again with virga env rebuild <name>`. Its unfinished operation is held by a live process. Otherwise it does step 6.

**`SnapshotLayer`** refuses a name `layer.Find` knows, a name `layer.Check` would refuse, and an environment whose `user.virga.layer` names no stored manifest. It runs `StopEnv`, then snapshots under `layer.Named` of the name and that manifest.

**`DeleteLayer`** refuses `empty`: `empty is the environment itself, virga env delete <name> deletes it`. **`PruneLayers`** deletes every stored manifest that isn't `current`, `empty`'s excepted, every manifest whose snapshot isn't whole, and every snapshot but `empty` that no manifest names.

- [ ] **Step 1: Write the failing tests.** `chain(keys...)` builds wanted manifests for empty, installed and clustered with those keys. `storedAt(layer, key, taken)` is a stored manifest.

```go
func TestRouteTo(t *testing.T) {
	// wanted keys e1, i1, c1.
	// stored e1, i1, c1:                         restore c1, build nothing.
	// stored e1, i1, c0:                         restore i1, build [clustered].
	// stored e1, i0, c0:                         restore e1, build [installed, clustered].
	// stored e0, i0, c0:                         recreate, build [installed, clustered].
	// stored nothing:                            recreate, build [installed, clustered].
	// stored e1, i1, c1 with rebuild:            restore i1, build [clustered].
	// stored e1 with rebuild, the chain to empty: recreate, build nothing.
	// stored e1, i1, c0 at noon and c9 at one, reuseStale: restore c9, stale isn't empty, build nothing.
	// stored e1, i1 and no clustered, reuseStale: restore i1, build [clustered].
	// stored e1, i1, c1, reuseStale:             restore c1, stale is empty.
	// wanted keys all "", stored e1, i1, c1:     recreate.     With reuseStale: restore c1.
}
func TestWhole(t *testing.T) {
	// manifests for {empty, e1}, {installed, i1} and {clustered, c1}, snapshots [empty, installed-<i1's 12>]: empty and installed.
	// a manifest that isn't JSON: an error that names its layer and key.
}
func TestCurrent(t *testing.T) {
	// wanted clustered c1. The stored clustered c1 is current, c0 isn't.
	// a named layer on clustered c1 is current, and one on it too. A named layer on clustered c0 isn't, nor is one on that.
	// a named layer whose manifest below isn't stored isn't.
}
func TestAbandonUnfinished(t *testing.T) {
	// records in a temporary state directory with an unfinished record of cluster "env:a:1" that no process holds:
	//   it is abandoned, and the run printed a line with its id and "abandoned".
	// no unfinished record: nil, and nothing printed.
	// the record is held by this process: an error that errors.Is ErrRefused, and the record is still unfinished.
}
```

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `runtime/layers.go`.** What takes an environment is proven by Task 12.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `runtime: Restore a layer by its key or build it`.

---

### Task 10: the layers on the command line

**Files:**
- Create: `cluster/layers.go`, `cli/power.go`, `cli/snapshot.go`
- Modify: `virga.go`, `cmd/virga/main.go`, `cli/cli.go`, `cli/env.go`
- Test: `cli/cli_test.go`, `cli/snapshot_test.go`

**Interfaces:**
- Consumes: `Run.Ensure`, `StartEnv`, `StopEnv`, `LayerStates`, `RestoreLayer`, `SnapshotLayer`, `DeleteLayer`, `PruneLayers`, `layer.Check`, `layer.NewHasher`.

```go
// cluster/layers.go

// Clustered is the cluster formed, every node joined with its local pools.
var Clustered = layer.New("clustered", layer.Installed, Bootstrap.With(BootstrapArgs{}))

// virga.go, in Setup, passed on to cli.Config
Layers []layer.Layer

// cli/cli.go, in Config
Layers []layer.Layer
Code   layer.Coder // nil is layer.NewHasher("")
```

`cmd/virga` sets `Layers: []layer.Layer{cluster.Clustered}`. `cli.Run` runs `layer.Check` with the modules before anything else and exits 2 with its error.

| Command | What it does |
|---|---|
| `virga env create [name]` | gains `--layer <layer>`, `installed` when not given. It runs `Ensure`, then `StartEnv`, and unlocks. The name that is taken is refused before `Ensure`, as now. Its last line stays `environment <name> is installed at <release>`, followed for another layer by `environment <name> is at layer <layer>`. |
| `virga env start [name]` | locks, `StartEnv`, unlocks |
| `virga env stop [name]` | locks, `StopEnv`, unlocks. `--force` stops every machine at once, as a power cut does. |
| `virga env rebuild <layer> [name]` | `Ensure` with `Rebuild`, and `--release <release>` as the wanted release. It ends stopped, unlocks and says `virga env start <name> starts it`. |
| `virga env snapshot create <snapshot> [name]` | locks, `SnapshotLayer`, unlocks, names `virga env start` |
| `virga env snapshot restore <layer> [name]` | locks, `RestoreLayer` with `--reuse-stale`, unlocks, names `virga env start`. A refusal comes before any machine is stopped. |
| `virga env snapshot list [name]` | `LayerStates`, with `--format` and `-c` as the other lists have them |
| `virga env snapshot delete <layer> [name]` | locks, `DeleteLayer` with `--key <key>`, a line per snapshot deleted, unlocks |
| `virga env snapshot prune [name]` | locks, `PruneLayers`, a line per snapshot deleted, unlocks |

- `name` is the topology's name when not given, as for `virga env show`.
- A layer `layer.Find` doesn't know is refused with exit code 2 for `create --layer` and `rebuild`, and the error lists the layers the binary knows.
- `virga env snapshot list` has the columns `LAYER` (`l`), `KEY` (`k`, its first 12 characters, `-` when never built), `BELOW` (`b`), `TAKEN` (`t`, RFC 3339, `-`), `STATE` (`s`: `current`, `stale` or `not built`) and `RUNS` (`r`: `yes` or empty). `json` and `yaml` print every `LayerState` whole, `Changed` included.
- `virga env show` gains `layer`, the name and key of `user.virga.layer`.
- Every new command has a summary, a description, examples and its exit codes, and the group `virga env snapshot` its own help. `virga env`'s description and examples name the new commands.
- A run on an environment that these commands start gets the host's trace, as `startEnv` does it.

- [ ] **Step 1: Write the failing tests.** They need no host: the tests' Incus configuration has no `virga` remote, as `TestNeverTheDefaultRemote` sets it up.

```go
// cli/cli_test.go
func TestLayersAreChecked(t *testing.T) {
	// Config.Layers with two layers named "clustered": exit 2, stderr names clustered, and no command ran.
}

// cli/snapshot_test.go
func TestEnvCommandsNeedTheVirgaRemote(t *testing.T) {
	// each of: env start, env stop, env stop --force, env rebuild clustered, env snapshot create mine,
	// env snapshot restore clustered, env snapshot list, env snapshot delete clustered, env snapshot prune:
	// exit 2 and stderr has "incus remote add virga unix://".
}
func TestEnvCommandUsage(t *testing.T) {
	// exit 2 with "--help shows its usage" for: env rebuild, env snapshot restore, env snapshot create, env snapshot delete,
	// env start a b, env snapshot list --cluster home, env stop --env lab.
}
func TestSnapshotColumns(t *testing.T) {
	// the table of [a current clustered that runs, a stale installed, a platform never built]:
	//   clustered  0123456789ab  installed  <its time>  current    yes
	//   installed  ...           empty      <its time>  stale
	//   platform   -             clustered  -           not built
	// -c ls gives LAYER and STATE alone.
}
```

`TestHelpIsComplete` already walks every command, and has to pass with the new ones.

- [ ] **Step 2: Run `go test ./cli/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Add `Clustered`, `Setup.Layers` and `Config.Layers`,** then the commands.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga env snapshot --help` lists `create`, `restore`, `list`, `delete` and `prune`, and `go run ./cmd/virga env create --help` shows `--layer`.
- [ ] **Step 5: Commit** `cluster: Declare the clustered layer`, `virga: List the layers a binary knows`, `cli: Add env start, stop, rebuild and snapshot`, then `cmd/virga: Know the clustered layer`.

---

### Task 11: `harness.Start`

**Files:**
- Create: `harness/harness.go`
- Test: `harness/harness_test.go`

**Interfaces:**
- Consumes: `virga.Setup`, `runtime.Start`, `Run.Ensure`, `Run.StartEnv`, `Run.Observe`, `Run.Wait`, `substrate.Connect`, `env.SettingsFromEnv`, `release.Store`.

```go
// Package harness is what a scenario drives a virtual cluster with.
package harness

// Binding says who carries an operation out. The bindings come with phase 5.
type Binding interface{ binding() }

// Bindings are a scenario's bindings, by operation.
type Bindings map[op.Definition]Binding

// Cluster is a test's virtual cluster.
type Cluster struct{ /* the environment and the run */ }

// Start takes the environment's lock, restores the layer by its key or builds it, and starts the cluster. It fails the test when any of that fails. The lock is released when the test ends, and the environment stays as the test left it.
func Start(t testing.TB, s virga.Setup, l layer.Layer, b Bindings) *Cluster

// Check asserts a check on one observation.
func (c *Cluster) Check(t testing.TB, check model.Check)

// Eventually waits for a check as a wait in a plan does, 5 minutes at most.
func (c *Cluster) Eventually(t testing.TB, check model.Check)

// Env is the cluster's environment.
func (c *Cluster) Env() *env.Env

// options are what a test run's environment variables ask for.
type options struct {
	env        string // VIRGA_ENV, else the topology's name
	release    string // VIRGA_RELEASE
	settings   env.Settings
	reuseStale bool // VIRGA_REUSE_STALE
}

func optionsFor(top *topology.Topology) (options, error)
```

- `Start` refuses, with `t.Fatal`, a layer that `layer.Find` doesn't find among `s.Layers`, and a setup `layer.Check` refuses.
- The run prints to the test: each line of it is a `t.Log`. A failure's message ends with the path of the run's log.
- The lock's command is `go test <the test's name>`.
- `Eventually` is a `plan.Wait` named `eventually`, so its timeout prints the diagnosis.

- [ ] **Step 1: Write the failing test.**

```go
func TestOptionsFor(t *testing.T) {
	// nothing set:                     the topology's name, no release, zero settings, reuseStale false.
	// VIRGA_ENV=lab VIRGA_RELEASE=1 VIRGA_POOL=fast VIRGA_SECUREBOOT=true VIRGA_REUSE_STALE=1: each of them read.
	// VIRGA_REUSE_STALE=maybe:         an error that names the variable.
}
```

- [ ] **Step 2: Run `go test ./harness/`.** Expected: FAIL, the package doesn't exist.
- [ ] **Step 3: Implement `harness/harness.go`.** `Start`, `Check` and `Eventually` are proven by Task 12.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `harness: Start a test from a layer`.

---

### Task 12: the proof on three nodes

**Files:**
- Create: `test/system/layers_test.go`
- Modify: `test/system/bootstrap_test.go`

**Interfaces:**
- Consumes: everything above, through `cli.Run` and `harness.Start`.

`TestLayers` runs `cli.Run` in the test's process with the reference topology under the test's name, the modules `incusos` and `cluster`, and the layer `cluster.Clustered`. Its steps share one environment.

Decisions:
- **The source the keys are hashed from is a copy.** Before its first step the test copies every file `git ls-files` lists from the repository's root to a temporary directory and makes that its working directory with `t.Chdir`. The copy has the module's path, so `NewHasher("")` hashes it with `go list`, and the test edits it freely. The checkout is never touched.
- **Two releases.** `A` is the second newest on `stable` and `B` the newest, as `TestPinHoldsThePreviousStable` finds them. With one stable release upstream the `release` step is skipped. `VIRGA_RELEASE` isn't read by this test.
- **"In seconds"** is under a minute for `virga env snapshot restore clustered` on three nodes, and the time is logged.

- [ ] **Step 1: Write the system test.**

```go
func TestLayers(t *testing.T) // the steps below, each a t.Run that stops the test when it fails

// create:    env create <name> --layer clustered --release A: exit 0, "layer installed: built, key ..." and
//            "layer clustered: built, key ...", then cluster healthy: exit 0.
//            env snapshot list --format json: empty, installed and clustered, each current, clustered running.
//            env show: layer is clustered. The keys are remembered for the steps below.
//            t.Logf("SETTLED: the manifest of clustered is %d bytes", ...), read from the project's config.
// stop:      env stop: exit 0. Its "step power off <node>: done" lines are three, and the last is the member
//            that had the role database-leader, read through a plain client before the stop.
//            "post no member answers: ok". Every machine is stopped, read through the raw client.
//            t.Logf("SETTLED: %s was off %s after it was asked", ...) per member, from the times of the "started" and
//            "done" lines of its power-off step in the operation's log.
//            env stop again: exit 0 with "already stopped". cluster healthy: exit 1.
// start:     env start: exit 0, "wait every member is online: done". cluster healthy: exit 0. incusos ready: exit 0.
//            t.Logf("SETTLED: the leader remedy ran: %v", ...), whether stdout has "remedy restart Incus".
//            The project has no user.virga.kept.cluster.
//            env start again: exit 0, and its note says that no list of apps is kept.
// restore:   env snapshot restore clustered, timed: exit 0 in under a minute, "layer clustered: restored".
//            t.Logf("SETTLED: restoring clustered took %s", ...). Every machine is stopped.
// harness:   VIRGA_ENV is the name. harness.Start(t, setup, cluster.Clustered, nil): its log has
//            "layer clustered: restored" and no "building". c.Check(t, cluster.Healthy) and c.Check(t, incusos.Ready).
// stale:     "// an edit" appended to cluster/state.go of the copy.
//            env snapshot list --format json: clustered isn't current and its changed has
//            "package hosaka.cc/virga/cluster changed". empty and installed are current.
//            env snapshot restore clustered: exit 2, stderr has "package hosaka.cc/virga/cluster" and "--reuse-stale".
//            The machines still run and the project's keys are as before.
// reuse:     env snapshot restore clustered --reuse-stale: exit 0,
//            "layer clustered: stale, reused: package hosaka.cc/virga/cluster changed".
//            env start: exit 0. cluster healthy: exit 0.
// tests:     cluster/state.go of the copy put back: the three keys are create's again.
//            A comment appended to cluster/bootstrap_test.go and to test/system/layers_test.go of the copy:
//            the three keys are still create's.
// unknown:   in a subtest whose working directory is an empty directory: env snapshot list: exit 0, no layer is current,
//            and each one's changed has "outside its source". env snapshot restore clustered: exit 2 with "--reuse-stale".
// release:   env rebuild clustered --release B: exit 0, "layer installed: building" and "layer clustered: building",
//            and no line with "creating it again". The environment's id is create's. env show: release B.
//            env start: exit 0. Every node's RELEASE in status is B. cluster healthy: exit 0.
//            env snapshot list: installed and clustered are listed twice each, once current and once stale with "the release changed".
//            env snapshot prune: exit 0, two lines. env snapshot list: three rows, all current.
// named:     env snapshot create mine: exit 0, every machine is stopped. env snapshot list: mine, below clustered, current, running.
//            env snapshot create clustered: exit 2. env snapshot delete mine: exit 0, and it is gone from the list.
//            env snapshot delete empty: exit 2, naming virga env delete.
// delete:    env delete: exit 0, nothing of the environment is left.
```

- [ ] **Step 2: Run `just system -run TestLayers`.** Expected: PASS in about half an hour. Read a failure against these before changing code:
  - `stop` fails at the last `power off` step with no route to the node: the last member's Incus doesn't serve `/os` once the others took the quorum, decision 3. Stop and report it with the node's diagnosis. The fallback is to ask every member without waiting for the one before: the power-off steps lose their `Done`, each `Do` passes over a member nothing answers at, and the wait after them stays.
  - a `power off` step didn't take effect within 15 minutes: report the member and the times of the others. A virtual member with no app should be off in well under a minute, so this is a member that hangs in its shutdown and not a deadline to raise.
  - `stop` passes and a machine is still running a minute later: IncusOS takes longer to shut down than `stopGrace`. Report the time, don't raise the bound without it.
  - `start` times out in `every member is online` and the remedy ran: report the diagnosis. The remedy reads 50 journal entries of the unit `incus`, and the line may be older than that or in another unit.
  - `start` never reaches poweron: `formed` saw no node answer clustered. A member answers `GET /1.0` only once the database has a quorum, so look at whether two of three machines run.
  - `restore` takes over a minute: report what the pool's driver is and where the time went, from the run's log.
  - `stale` finds `installed` stale too: something `hosaka.cc/virga/install` imports reaches the `cluster` package, which the lint should have refused.
  - `tests` finds a key changed: the hash took a test file. `go list`'s `GoFiles` has none, look at which list did.
  - `release` recreates the environment: `empty`'s inputs hold the release. They must not, decision 11.
  - The three nodes need about 12 GiB. A node that stops during the install with the host short of memory isn't a bug in this phase.

- [ ] **Step 3: Let `TestBootstrap` use the `installed` layer.** `create` no longer stops, snapshots and starts the nodes. `restore` becomes `virga env snapshot restore installed` and `virga env start`, each expected to exit 0, and the helpers nothing else calls go. `founder`, `join` and `settles` then prove that a restore puts back what was kept and abandons the unfinished operation.
- [ ] **Step 4: Run `just system`,** every system test. Expected: PASS.
- [ ] **Step 5: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 6: Commit** `tests: Add the system test for power and layers`, then `tests: Restore the installed layer in the bootstrap test`.

---

### Task 13: the record of the phase

**Files:**
- Modify: `docs/SPEC.md` (sections 5.1, 5.5, 5.7, 5.8, 6.2, 6.3, 9, 10.1, 10.2, 11, 14, 15.3)

- [ ] **Step 1: Record the decisions** in `docs/SPEC.md`, each where its subject is:
  - 5.1: `runtime` also stops and starts an environment and brings it to a layer. `env` keeps a layer's snapshots and manifests.
  - 5.5: a module removes what it keeps by keeping nil. "Observing": a real cluster that stopped answering is observed from the earlier model, decision 8.
  - 5.6: the log has a line when a step begins, and a gate may pass on what its record has as begun, `Plan.Began`. The sentence that a gate is a function of the live model gains that, with poweroff's gate as its example.
  - 5.7: what builds each layer and what data it reads, decisions 10 and 11. One input per released module, decision 12. When a binary counts as released, and the three reasons it can't tell its code, decision 13. `empty` and how it is rebuilt, decision 9. `--reuse-stale` and the layer it applies to, decision 15. A named layer's key from the command line, decision 17. A layer is there when every machine has its snapshot and the project its manifest.
  - 5.8: the wanted release and `virga env rebuild --release`, decision 14. `virga env create --layer`. What `virga env stop`, `stop --force` and `start` do, decisions 6 and 7.
  - 6.2 "Reaching a node's IncusOS API": at Incus v7.8.0 the handler in `cmd/incusd/daemon.go` leaves the `os` API out of the 503 of a daemon that is starting or shutting down, which differs from what was read at `42684fb`. Write what Task 12 saw of it.
  - 6.3: the rule an entry of the list counts by, where poweron picks and what its postcondition says now, decision 23. `op.Power`, decision 1. Poweroff's gates and what a resume passes, decision 2, the step that keeps the list, what it adds to and what it drops by `last_used_at`, decision 4, the members one after the other with 15 minutes each and where that number comes from, decision 3. Poweron's gate, decision 5, that it removes the list, decision 21, its deadlines and what its notes say. The two hooks, `PowerOffer` and `PowerOner`, each with its moment. The order of poweron's steps is decision 22's already, here and in 6.4 and 6.5, so check that the three still agree.
  - 9: the commands' arguments, `--force`, `--layer`, `--release` and `--key`, and where a restore and a rebuild leave the environment, decision 16.
  - 10.1: `harness.Start`'s environment variables, decision 18, and that `Check` and `Eventually` came with it.
  - 15.3: a row for `op.Power`, and one for a gate that reads its record, decision 2.
- [ ] **Step 2: Give the deferred items a home** in section 14:
  - Phase 5 "Delivers": a named layer's key takes the hash of the test package with `c.Snapshot`, decision 17. The list of lost nodes, cleared by a restore and honoured by `virga env start`, decision 20.
  - Phase 5 "Proven by": a power-off stops the probe and the power-on starts it again, the first app a virtual cluster has, decision 19.
  - Phase 7 "Delivers": `virga test --reuse-stale` sets `VIRGA_REUSE_STALE`.
- [ ] **Step 3: Write what was settled.** Section 14's phase 4 gets a "Settles" with what `TestLayers` logged: whether the last member still served `/os` for its power-off, how long each member took to go off, whether the leader remedy ran, how long a restore of `clustered` took, and the size of a manifest. Its "Proven by" names the test and the step for each proof, as the phases before do.
- [ ] **Step 4: Update the status.** Section 10.2 gets a paragraph on what `TestLayers` costs, from Task 12's run. Section 11's first line names phase 4, and its `poweroff, poweron` row gets the date under "Decide tests" and "yes" with the date and the releases under "Virtual cluster". "Real hardware" stays empty.
- [ ] **Step 5: Run `just check`.** Expected: exit 0.
- [ ] **Step 6: Commit** `docs: Record what phase 4 decided and settled`.

---

## Proof

Phase 4 is done when `just check`, `just test` and `just system` pass on the workstation and section 14's five proofs map to these:

| Proof in SPEC 14 | Where |
|---|---|
| a second start from `clustered` restores in seconds and the cluster is healthy after `poweron` | `TestLayers`, "restore" and "harness" |
| editing a comment in the cluster module makes `clustered` stale and names the package | `TestLayers`, "stale", and `TestCodeSeesAComment` |
| `--reuse-stale` restores it anyway and says what changed | `TestLayers`, "reuse", and `TestRouteTo` |
| editing a test rebuilds none of the declared layers | `TestLayers`, "tests", and `TestCodeIgnoresTests` |
| another release rebuilds everything from `installed` up | `TestLayers`, "release", and `TestKeyChangesWithEachInput` |

The power operations on their own: `TestLayers`, "stop" and "start", `TestPowerOffPlan`, `TestPowerOnPlan`, `TestPowerHooks` and `TestPowerOnRecordedModels`.
