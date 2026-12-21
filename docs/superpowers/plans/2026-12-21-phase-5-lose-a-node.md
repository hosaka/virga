# Phase 5: Lose a Node Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A scenario kills a node of a virtual cluster, removes it with `virga cluster remove`, reinstalls it and joins it again over its old pool, with a probe's data intact on a member that survived, and the same removal passes when an external command or a person carries it out.

**Architecture:** A new engine package `fault` kills, starts and reinstalls an environment's node, and the environment keeps the nodes it lost. `cluster` gains `remove` and its `Remover` hook. `op` lets a spec be carried out by an external command, and `runtime` carries an operation out by a command or by hand in place of its plan's gates and steps, checking the plan's postconditions either way. `harness/probe` packs the running executable into a container image and writes a marker a scenario reads back. `harness` gets the rest of its calls, its bindings and named layers keyed by the test's own code. The power and layer fixes phase 4 left land on the way, each in the package it belongs to.

**Tech Stack:** Go 1.26.10, `github.com/lxc/incus/v7` (`client`, `shared/api`, `shared/cliconfig`, `shared/osarch`), `github.com/klauspost/pgzip` for the probe's image, `debug/elf` for its static check, `archive/tar`, `os/exec` for external commands. No new dependency.

**Spec:** `docs/SPEC.md` section 14 "Phase 5: lose a node", which draws on sections 5.5 "Observing", 5.6, 5.7 "The key" and "Getting to a layer", 5.8, 5.9, 6.1, 6.2's routes, 6.3 "`virga cluster join <node>`", "The drive rule", "`virga cluster remove <member>`", "`virga cluster poweroff`" and "`virga cluster poweron`", 7.1 "External commands", 7.2, 7.4, 8.2, 9 and 10.1. Read those before a task. Where this plan and the spec differ, the spec is right, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`, Go 1.26.10. Package names are the ones in SPEC 5.1. This phase adds `fault` and `harness/probe`, both engine.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. This phase adds none.
- **Name the remote in every incus command,** `virga:` for test machines. This workstation's default remote is a production cluster. A command a test runs inside a client configuration Virga wrote names that configuration's remote, as `<remote>:node-1`.
- **Nothing of this phase is run against a real cluster.** No command with `--cluster`, by an executor or by anyone on the executor's behalf, never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. The paths behind `--cluster` are proven on the fakes of `internal/fake` and on client configurations in temporary directories.
- The engine imports no module. `incusos` and `cluster` are imported by `cmd/virga`, by each other's public parts and by `test/` only. A module never imports cobra. `test/lint/engine-imports-no-module.sh` enforces both.
- Operations and observers never use the incus-agent, SPEC 7.2. The probe is reached through the Incus API of its member, never the agent.
- Faults and the harness take an environment, never a real cluster. Neither has a way to name a remote.
- The model, a record, a manifest and the run's log hold no secrets. A client key written for an external command or a shell is in a directory only this user can read, and is removed when the command or the shell ends.
- Nothing is reused silently. A snapshot is restored when its key matches, or with `--reuse-stale` or `VIRGA_REUSE_STALE` and a line that says what changed.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed. An external command answers the same way.
- Exact values from the spec: the lost nodes are the project's `user.virga.lost`, a test waiting on a person is `user.virga.continue`, an external command gets `INCUS_CONF`, its arguments as JSON on stdin, `VIRGA_OPERATION` and `VIRGA_TARGET` set to `virtual` or `real`. A member is removed by force with `DELETE /1.0/cluster/members/<member>?force=1`. The probe is the running executable, statically linked, packed into an image the engine uploads.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `tests:` for `test/`, `tools:` for `justfile`, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit a package before the tests of another package that use it.
- Unit tests only where logic is pure, a fake HTTP server is enough, or a temporary directory or Go module is. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`.

## Decisions this plan makes

The spec leaves these open, or says something the code can't do as written. Task 19 records each in SPEC.md.

1. **The core reads every candidate at once** and takes the first answer from a cluster member, cancelling the others. When none answers as a member it waits for all and decides as it does now: the first entry by candidate order that answered unclustered, else the earlier model when nothing answered, else the error. A member that is down then costs nothing once another answers. SPEC 7.2's "tried in order, the one that last worked first" becomes "all at once", for the reason the row gives: the first address may be the member that's down. `Server.Address` is whichever member answered first.
2. **A carried operation writes no record.** A command or a person carries it out, the engine has none of their steps to resume from, and a command's refusal changed nothing. The run refuses a cluster with an unfinished operation as every run does, builds the plan for its postconditions and its notes, prints the notes, lists the carrier and the postconditions for a dry run or a real cluster, asks for the confirmation on a real one, carries the operation out and waits for the postconditions as one wait named `postconditions`, 5 minutes, as SPEC 5.6 has it. It ends with `operation <module>.<operation>: done`. `virga operation resume` of an id that has no record is refused as now.
3. **An external command's environment.** `INCUS_CONF` is a new directory, mode 0700, with `config.yml` whose only remote, and its default, is the target under the target's name, `client.crt` with the certificate the run uses, `client.key` a symlink to the run's key when that is a file, as a real remote's is, else a copy of it, mode 0600, and `servercerts/<name>.crt` with the cluster's certificate. A run that is killed can't remove the directory, and a symlink left behind is better than a copy of a production key. `INCUS_GLOBAL_CONF` is an empty directory inside it, so no system-wide remote is merged in, and `INCUS_REMOTE` is left out, since it overrides the default remote. The directory is removed when the command ends, whatever its end. The command gets the intent's JSON on stdin, `VIRGA_OPERATION` as `<module>.<operation>`, `VIRGA_TARGET` as `virtual` or `real`, and runs in the process's working directory. A stdout line that is a JSON object with a string `message` prints as `command <path>: <message>`. Every other line, and stderr, goes to the run's log, and a failure's error ends with stderr's last 20 lines. Exit code 0 is done, 2 is `refused, nothing changed: the command <path> refused: <stderr's last line>`, any other fails with its exit code.
4. **A spec carried out by a command** has `Command`, the tool's path, and `Posts`, a function of the arguments that gives its postconditions, and no `Plan`. `op.New` panics on a spec with both `Plan` and `Command`, with neither, or with `Posts` and no `Command`. The intent's `Plan` adds only the postconditions. `Definition` gains `Command()`, `""` for an operation carried out by its plan. The CLI carries such an operation out by its command, on a real cluster as well, and its help says so.
5. **A layer's key takes the executable of a command spec:** an input `command <path>` with the SHA-256 of the file, for each intent whose operation has a `Command`. A file that can't be read fails the key.
6. **Bindings apply to `c.Do`, `c.Refused` and `c.Fails`.** `harness.Start` builds a layer by its intents' own specs. Builds through bindings come with phase 10, whose scenarios bind poweroff and poweron to the configuration's scripts.
7. **`c.Fails` needs a plan's record,** so it fails the test for a bound operation. `Resume(t, intent)` takes an intent of the record's operation, not bare arguments, so the compiler checks their type. Its positionals have to be the record's, or the test fails, and its flags replace the recorded ones, as `virga operation resume` does. `c.Refused` returns the refusal so a scenario can read why.
8. **A test that waits on a person** sets `user.virga.continue` to `waiting`. `virga env continue` refuses with exit 2 unless it is `waiting`, then sets `continued`. The test polls every 2 seconds, and removes the key once it reads `continued` or when its context ends. An old `continued` can't let a later pause pass, since the pause sets `waiting` first.
9. **By hand, the runbook** prints before the pause, as lines of kind `runbook`: `check first: <gate>` for each gate, `<n>. <Say>`, or its name when it has none, for each step and `<n>. wait until <wait>, within <deadline>` for each wait, numbered in plan order, and `then Virga checks: <postcondition>` for each postcondition. Then `waiting for virga env continue <env>. virga env shell <env> opens a shell on its cluster`.
10. **`virga env shell [name] [-- command...]`** writes the configuration of decision 3, prints which remote it names, and runs `$SHELL`, `/bin/sh` when unset, with the environment of decision 3. A command after `--` runs in place of the shell, which is how an agent and a test use it. Without a command and with a stdin that isn't a terminal it refuses with exit 2, since a shell would wait on it. It exits with the shell's or the command's exit code. It takes no lock, since the test that waits on a person holds it, and it removes the directory when it ends. On an environment whose nodes aren't clustered the remote is the first node by name that answers.
11. **Faults.** `Kill` stops the machine by force, then records the node as lost. `Start` refuses a node that isn't lost, starts its machine, then takes it off the list. `Reinstall` installs the node again with its drives as they are and takes it off the list. A node the topology lacks is an error of each. Every install now restores only the machine's `empty` snapshot, its root disk, TPM and firmware variables, and not its drive volumes: an install from `empty` already had its drives brought back by the layer's restore, and a reinstall must keep them.
12. **The lost list** is `user.virga.lost`, a JSON array of node names, sorted. A restore removes it in the same project update that records the restore. `virga env start` starts no lost machine, asks no lost node whether it's clustered, waits for no lost node to be ready, and says which nodes it leaves down. `virga env show` lists the lost nodes.
13. **remove's two gates.** `<member> is lost` refuses a member the plan's model lacks, `<member> isn't a member of the cluster`. It passes when the live model lacks it, since a resume finds it removed. It refuses a member that isn't `Offline`, one whose Incus answers at its address, and one whose IncusOS answers by any route the incusos client has, its fallback listener included, as the model's incusos part says. A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. `the database keeps a majority without <member>`: the voters are the members whose roles have `database` or `database-leader`. Without the member, more than half of the voters left have to be `Online`.
14. **Repointing a real cluster's remote** needs the configuration the remote came from: `module.Target` gains `Config`, its `config.yml`, which `runtime.ForRemote` sets. The step drops `https://<member's address>` from the remote's addresses and its last working address, adds the first online member's address when none is left, and saves the configuration. It never writes `config.yml` in place, since `SaveConfig` truncates the file it writes and a write cut off halfway loses every remote: it saves to a temporary file in the same directory, gives it the original's mode, syncs it, renames it over the original and syncs the directory. A `config.yml` that is a symlink is resolved first, so the link stays and its target is replaced. It has no `Done`, so the record decides whether it ran. It is planned only when the incusos part isn't `Virtual`.
15. **The probe.** The image is a gzipped tarball: `metadata.yaml` with the host's architecture by Incus's name and the executable's modification time as `creation_date`, and `rootfs/` with `dev`, `proc`, `sys`, `tmp`, `etc`, `data` and the executable as `sbin/init`, every entry owned by root with the same modification time, so the same executable makes the same fingerprint. The container `virga-probe-<node>` is created on its member with `environment.VIRGA_PROBE: "1"`, a root disk on a pool and the custom volume `virga-probe-<node>` of the same pool at `/data`. The pool is the first by name of the cluster's pools. A process that starts with `VIRGA_PROBE` set is the probe and nothing else, from an `init` of `harness/probe`: without arguments it is the container's init, reaps children and exits 0 on `SIGPWR`, `SIGTERM` or `SIGINT`. `write <path> <text>` writes the file and syncs it and its directory, and `read <path>` prints it. The marker is 16 random hex bytes at `/data/marker`. The executable must have no `PT_INTERP` and no needed library, or the probe fails before anything is uploaded and names `CGO_ENABLED=0`. `just system` sets that.
16. **A named layer a test takes** is declared as a value, `layer.Named(name, below)`, so `harness.Start` can be given it. Its key is of its name, the key of the layer it was taken on and the code of the test binary that took it: every package of its test package and everything they import, its test files included, built with its tags, `Hasher.Tests`. `c.Snapshot(t, name)` stops the cluster, takes the layer and starts the cluster again. `harness.Start` restores a named layer only when its whole key matches, or with `VIRGA_REUSE_STALE` the newest of its name, and never builds one: it fails the test and says that the test that calls `c.Snapshot` makes it. `virga env snapshot list` and `prune` can't hash a test binary, so they judge a named layer by the layer below it, as they do now.
17. **`virga env start` waits for poweron's gates** before it runs poweron, as a wait named `the gates of cluster.poweron hold`, within what is left of its 15 minutes. A gate that refuses on a list that can't be read yet is waited out, and a real `virga cluster poweron` still refuses at once.
18. **The wait for the nodes to say whether they are clustered** is the run's: it prints its report whenever it changes, as a wait does, ends a round at the first node that answers clustered and cancels the others, and on a timeout gives the last whole round's report. `runtime.FormedDeadline` is exported, as `module.RequestTimeout` is, so a system test can shorten it.
19. **A stop observes once.** `Request.Observed` gives `Operate` the model it plans from, and `StopEnv` passes the one it decided by.
20. **`virga env create` checks the name inside the lock.** The project is the lock of an environment not made yet, since Incus creates a project of one name once. `runtime.Want.New` creates and never opens: an environment that is there, or a project that Incus says exists already, is refused with `env.ErrExists` and no environment, so the loser of two creates isn't told to delete the winner's.
21. **The kept list's edges.** A carried-over entry takes the app's `boot.autostart.priority` as it is now, since Incus gives a stopped app's config, and the one it was noted with serves only an app whose member isn't `Online`. An app whose location names no member is judged by its status and `last_used_at` as any other, since Incus gives both. `--all-stopped` starts the apps of a member that wasn't `Online` when it planned: each is an entry with no `last_used_at`, which counts while its app is `Stopped` whatever its `last_used_at`, so the start step picks it when it begins.
22. **poweron's member wait** is named `every member is online and answers for its pools`. The cluster module's diagnosis of a node adds, from the model, why each pool's read on it failed.
23. **The stops and starts of apps.** A stop passes over an app Incus no longer has, with a line. A start that fails is followed by a read of the instance, and one that runs counts as started: no error text of Incus is parsed. Each try waits for its operation within what is left of the step's 10 minutes.
24. **A refusal inside a layer's build or after `virga env start` started a machine** reads `refused after the environment changed: <reasons>`.
25. **`Action.Keep` removes the document for a nil pointer, slice or map** as for an untyped nil.
26. **remove says what the forced removal deletes,** in notes, so before the confirmation and in a dry run. Incus deletes the member's instances, and every volume on the member's local pools goes with them, custom volumes no instance uses included, since `storage_volumes.node_id` references `nodes` `ON DELETE CASCADE` in Incus's cluster schema. Volumes on a remote pool such as LINSTOR survive, as rehearsed on 2026-12-14. The cluster part gains what that takes: each instance's `Pools`, the pools of its disk devices from the expanded devices its list already has, `Drivers`, each pool's driver and whether Incus calls it remote, from `GET /1.0/storage-pools?recursion=1` in place of the names and `GET /1.0`'s `storage_supported_drivers`, and `Volumes`, the custom volumes of each pool that isn't remote with the member each is on, from `GET /1.0/storage-pools/<pool>/volumes?recursion=1&all-projects=true`. Incus answers that list from its database without reaching the members, so a dead member's volumes are listed too. A pool the model has no driver for counts as local. A volume list that fails leaves the volumes unread and the rest of the part read, so no other operation's gate depends on it.
27. **The incusos observer tries the fallback ports the other nodes report.** A real node's fallback port comes from an earlier model, SPEC 6.2, so a run's first observation has no fallback route to a node whose Incus is already down, the very node remove must not take for lost. Once every node is read, each real node that no route answered and whose port was unknown is tried at its host on each port the nodes read report for their listeners, by that route alone, in port order. The first that answers reads the node, with route `fallback`.

## Before the first system test

The same as the phases before, which the user has done on this workstation: the `virga` remote, `VIRGA_POOL` if an existing pool is used, and `VIRGA_SECUREBOOT=true`. Task 18 runs three nodes at once and needs about 12 GiB of free memory. Tasks 17 and 18 need the `incus` client on the path, which the test script and the by-hand step run inside the configuration Virga writes. An executor asks when something is missing, it doesn't do it.

## Review Focus

1. **A script that inherits the developer's Incus setup.** `INCUS_REMOTE` set in the shell, or a system-wide `config.yml` with a production remote: a plain `incus` in the script must still reach the cluster under test and nothing else. Test in Task 12.
2. **The client key left behind.** A command that fails, exits 2, or is killed when the run is interrupted, and a shell the user leaves with an error: the directory with the key is gone in every case. A real remote's key is a symlink there, and removing the directory leaves the key itself. Tests in Tasks 11, 12 and 18.
3. **A member that answers on its port but not as a member.** Incus is down on the node while IncusOS still serves on its fallback listener, or the node is booting: `remove` refuses, names what answers, and nothing changes, on a run's first observation too. Tests in Task 9.
4. **A continue with no test waiting, or one left from an earlier pause.** `virga env continue` refuses with exit 2, and a pause never passes on an old `continued`. Tests in Tasks 11 and 12.
5. **A probe from a binary that isn't static.** A `go test` run without `CGO_ENABLED=0` fails before anything is uploaded, with an error that names `CGO_ENABLED=0`. Test in Task 13.

---

## File structure

| File | Responsibility |
|---|---|
| `module/observe.go` | the core read from every candidate at once |
| `module/target.go` | `Target.Config`, `Target.ClientKeyFile` |
| `runtime/run.go` | `Run.Target`, a typed nil kept as nil |
| `runtime/power.go` | `StopEnv` and `StartEnv`: the lost nodes, the formed wait, poweron's gates, one observation |
| `runtime/operate.go` | `Request.Observed`, `Request.By` |
| `runtime/carry.go` | `Carrier`, `Command`, `ByHand`, a carried operation's run |
| `runtime/client.go` | `ClientConfig`, `ClientEnv` |
| `runtime/layers.go` | `Want.New`, `Want.Named`, `LayerStates` as a function, `afterChange`, a named layer's code |
| `substrate/machine.go`, `substrate/project.go` | a context on `Start` and `Stop`, `RestoreSystem`, `ErrProjectExists` |
| `install/install.go` | `Options.Nodes`, `Ready` with the run's log |
| `env/env.go`, `env/faults.go` | `Lost`, `SetLost`, `Pause`, `Continue`, `Continued`, `Unpause`, a restore that clears the lost list |
| `fault/fault.go` | `Kill`, `Start`, `Reinstall` |
| `op/op.go` | `Spec.Command`, `Spec.Posts`, `Definition.Command` |
| `layer/layer.go`, `layer/key.go`, `layer/code.go` | `Named`, `NamedManifest`, `Hasher.Tests`, a command's executable in a key |
| `incusos/module.go`, `incusos/client.go` | the fallback ports the other nodes report |
| `cluster/remove.go`, `cluster/state.go`, `cluster/module.go` | `virga cluster remove`, `Remover`, what a forced removal deletes and the reads it takes |
| `cluster/poweroff.go`, `cluster/poweron.go`, `cluster/module.go` | the fixes to the stops and starts of apps, the kept list's edges, the member wait, the diagnosis |
| `harness/probe/probe.go`, `harness/probe/image.go` | the probe, its image and its process |
| `harness/harness.go`, `harness/bind.go` | the rest of the harness |
| `cli/shell.go` | `virga env shell`, `continue` and `reinstall` |
| `cli/env.go`, `cli/snapshot.go`, `cli/operation.go` | the edges of the `virga env` commands, a command spec on the command line |
| `test/hooked/hooked.go` | the remove hook |
| `test/system/lose_test.go`, `test/system/testdata/remove.sh` | the phase's proof |
| `test/system/layers_test.go`, `test/system/env_test.go` | the probe through a power-off, and the tests phase 4 left |
| `justfile` | `CGO_ENABLED=0` for `just system` |

---

### Task 1: the core doesn't wait on a member that is down

**Files:**
- Modify: `module/observe.go`
- Test: `module/observe_test.go`

**Interfaces:**
- Produces: `observeCore` keeps its signature, decision 1. `readCandidate` takes a context the first clustered answer cancels.

Every candidate's `readCandidate` starts at once under one cancellable context. The first result with `ServerClustered` fills the core through `setCluster` and cancels the rest, and `observeCore` returns without waiting for them. Once every candidate has ended with none clustered, the results are taken in candidate order and decided as now: the first of `Entries` that answered unclustered, else Dark from the earlier model when no answer came back, else the error naming every candidate. A read that the first clustered answer cancelled isn't one of the reasons. `ctx`'s own cancellation still ends the observation with its error.

- [ ] **Step 1: Write the failing tests.**

```go
func TestObserveDoesntWaitOnACandidateThatHangs(t *testing.T) {
	// module.RequestTimeout 10s for the test. Entries: fake.Stalled(t)'s URL first, then a formed fake member.
	// Observe returns within 2s, Server.Address is the member's, and Members has it.
	// The same for an environment: Addresses {node-1: fake.Stalled(t), node-2: the member}.
}
func TestObserveFromAnyMember(t *testing.T) {
	// fake.NewCluster(t, 3), every member answering: Server.Address is one of the three, and Members has all three.
}
func TestObserveStandaloneByOrder(t *testing.T) {
	// two unclustered fakes as Entries: the core's one node is named after the first entry's ServerName.
}
```

The test at `module/observe_test.go:272` that wants `Server.Address` to be node-1's wants it to be one of the members' addresses with the cluster's fingerprint.

- [ ] **Step 2: Run `go test ./module/`.** Expected: FAIL, `TestObserveDoesntWaitOnACandidateThatHangs` takes `RequestTimeout`.
- [ ] **Step 3: Implement the concurrent read in `observeCore`.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `module: Read every candidate at once and take the first member that answers`.

---

### Task 2: a kept nil and a refusal after a change

**Files:**
- Modify: `runtime/run.go` (`document`, `Run.Target`), `runtime/layers.go` (`afterChange`)
- Test: `runtime/keep_test.go`, `runtime/layers_test.go`, `runtime/export_test.go`

**Interfaces:**

```go
// Target is the run's target, nil before SetTarget.
func (r *Run) Target() *module.Target
```

- `document(doc)` is nil for an untyped nil and for a nil pointer, slice, map or interface, by `reflect`, decision 25.
- `afterChange(err)` keeps the text of an error that isn't a refusal. For one that `errors.Is(err, ErrRefused)`, the first `refused, nothing changed` in its text becomes `refused after the environment changed`, decision 24. Neither is `ErrRefused`.

- [ ] **Step 1: Write the failing tests.**

```go
// runtime/keep_test.go
func TestKeepTypedNilRemoves(t *testing.T) {
	// a step keeps []StoppedApp{{...}} for module "m", a later one keeps []StoppedApp(nil): Load has nothing for "m".
	// The same with a (*struct{})(nil) and a map[string]int(nil).
}

// runtime/layers_test.go
func TestAfterChange(t *testing.T) {
	// a refusal "refused, nothing changed: gate topology: no nodes", wrapped as "layer clustered: %w":
	//   afterChange's text is "layer clustered: refused after the environment changed: gate topology: no nodes",
	//   and errors.Is(it, runtime.ErrRefused) is false.
	// errors.New("boom"): "boom".
}
```

`export_test.go` exports `AfterChange`.

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL.
- [ ] **Step 3: Implement both, and `Run.Target`.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `runtime: Remove a document kept as a typed nil`, then `runtime: Say a refusal after a change came after it`.

---

### Task 3: the edges of the `virga env` commands

**Files:**
- Modify: `substrate/project.go` (`ErrProjectExists`), `env/env.go` (`Create`), `runtime/layers.go` (`Want.New`, `LayerStates`), `cli/env.go` (`envCreate`, `layersAt`), `cli/snapshot.go` (`create`, `list`)
- Test: `test/system/env_test.go`

**Interfaces:**

```go
// package substrate

// ErrProjectExists means the host has a project of that name already.
var ErrProjectExists = errors.New("the project exists already")

// package runtime

// in Want
New bool // create the environment, refused with env.ErrExists when one of its name is there

// LayerStates are the environment's snapshots, each layer of Known first in chain order, then the named ones by name. It starts no run.
func LayerStates(e *env.Env, modules []module.Module, l Layers) ([]LayerState, error)
```

- `CreateProject` wraps `ErrProjectExists` when Incus answers that the project exists, `api.StatusErrorCheck(err, http.StatusConflict)`. `env.Create` turns it into the same refusal as its own `Exists` check, `ErrExists`.
- `Ensure` with `New` never calls `openLocked`: it refuses an environment `env.Exists` finds, and goes on to create otherwise. `cli`'s `envCreate` sets `New` and keeps its check before `Ensure`, so a name that is taken still leaves the pool alone. Since a refused `Ensure` returns no environment, `envCreate` no longer adds `is left as the failure left it, virga env delete <name> removes it` to it.
- `virga env snapshot create` names `virga env stop --force <name>` when its poweroff refuses, as `envStop` does, and says that a create after it takes the layer.
- `virga env snapshot list` connects, opens and calls `LayerStates` with no run, so it writes no run directory. `layersAt` takes a nil run, and then the release store's client logs nothing.
- `Run.LayerStates` goes. Its callers use the function.

- [ ] **Step 1: Write the failing tests.**

```go
// test/system/env_test.go
func TestEnvCreateRace(t *testing.T) {
	// two cli.Run "env create <name>" at once, each through cli.Run in a goroutine, the same name:
	// one exits 0, the other 2 with "already exists" and without "left as the failure left it".
	// The environment of the one that exited 0 is whole: env.Open succeeds and env show lists its nodes.
}
func TestEnvSnapshotRefusesARunningMachine(t *testing.T) {
	// one node, its empty snapshot taken, the machine started: e.Snapshot("x") fails naming the node,
	// and the machine still has every snapshot it had.
}
```

In `TestLayers` (Task 17), `env snapshot list` leaves the count of run directories under `$XDG_STATE_HOME/virga/runs` as it was.

- [ ] **Step 2: Run `just system -run 'TestEnvCreateRace|TestEnvSnapshotRefusesARunningMachine'`.** Expected: FAIL, the loser is told the environment is left as the failure left it.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run the same, `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `substrate: Tell a project that exists already`, `env: Refuse a project another create made first`, `runtime: Create an environment without opening one of its name`, `cli: Check a create's name inside the lock and list snapshots without a run`, then `tests: Race two creates and snapshot a running machine`.

---

### Task 4: the stops and starts of apps take what Incus answers

**Files:**
- Modify: `cluster/poweroff.go` (`stopApp`), `cluster/poweron.go` (`startApp`)
- Test: `cluster/poweroff_test.go`, `cluster/poweron_test.go`

**Interfaces:** `stopApp` and `startApp` keep their signatures, decision 23.

- `stopApp`: `GetInstance` answering 404 is no error, and `a.Say` gets `passed over <project>/<name>, Incus no longer has it`.
- `startApp`: after a start that fails, it reads the instance, and `Running` ends it with no error. A read that fails doesn't end it. Each try passes `changeState` the time left until `end`, not `startDeadline`. No try starts after `end`.

- [ ] **Step 1: Write the failing tests.**

```go
// cluster/poweroff_test.go
func TestStopPassesOverAGoneApp(t *testing.T) {
	// the group is a and b, the fake answers 404 for GET a: one PUT, for b, the error is nil, Say got "passed over default/a".
	// A resume of the step does the same: no error.
}

// cluster/poweron_test.go
func TestStartCountsARunningApp(t *testing.T) {
	// startRetry 10ms. The fake answers a's start with a FailedOperation "The instance is already running"
	//   and GET a with Running: one PUT, the error is nil.
}
func TestStartTriesWithinItsDeadline(t *testing.T) {
	// startDeadline 200ms, startRetry 10ms. a's start is an operation that never ends:
	// the step returns within 400ms with an error that names a.
}
```

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL.
- [ ] **Step 3: Implement both.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `cluster: Take a gone app and a running one in the stride of a stop and a start`.

---

### Task 5: the kept list's edges, the member wait and the pools in a diagnosis

**Files:**
- Modify: `cluster/apps.go` (`counts`), `cluster/poweron.go` (`listOf`, `pending`, `membersOnline`, the spec's `Description`), `cluster/module.go` (`Diagnose`)
- Test: `cluster/apps_test.go`, `cluster/poweroff_test.go`, `cluster/poweron_test.go`, `cluster/module_test.go`, `cluster/recorded_test.go`

**Interfaces:** decisions 21 and 22.

- `counts`: an entry whose `LastUsed` is zero counts while its app is `Stopped`.
- `listOf` with `--all-stopped`: every `Stopped` app with its `LastUsed`, and every app on a member of the model that isn't `Online` as an entry with no `LastUsed` and the priority Incus listed, so `starting` takes it as pending.
- `pending` stays false for an app whose location names no member.
- The wait's name is `every member is online and answers for its pools`. poweron's description says that every member's pools are read too, and that the remedy restarts Incus only on members that aren't `Online`.
- `Diagnose` adds, after the pool statuses its node gives, a line `pool <pool> through the cluster: <reason>` for each pool whose `Pools[pool][node].Unread` the model has.

- [ ] **Step 1: Write the failing tests.**

```go
// cluster/apps_test.go
func TestCountsAnEntryWithNoLastUse(t *testing.T) // zero LastUsed: true for a Stopped app last used at t1, false for a Running one, false for nil

// cluster/poweroff_test.go
func TestNoteTakesTheAppsPriorityNow(t *testing.T) {
	// Kept has z at t1 with autostart priority "3", z is Stopped, last used at t1, with priority "7": the noted entry has "7".
}

// cluster/poweron_test.go
func TestPowerOnAnAppOfNoMember(t *testing.T) {
	// a Stopped app whose Member is "none" and its entry with the same LastUsed: it is started, and no note names it.
	// The same app last used later: it is left alone and the note marks it started since the power-off.
}
func TestPowerOnAllStoppedTakesAnOfflineMembersApps(t *testing.T) {
	// node-3 Offline, its app c listed in Error with no LastUsed, Kept nil, --all-stopped:
	// a start step covers c. Its Do with the fake serving c Stopped with some last_used_at: one PUT for c.
	// The fake serving c Running: no PUT and no line for c.
}
func TestMemberWaitSaysWhatItWaitsFor(t *testing.T) // the plan has the wait "every member is online and answers for its pools"

// cluster/module_test.go
func TestDiagnoseGivesWhyAPoolReadFailed(t *testing.T) {
	// the model's Pools["data"]["node-2"] is Unread "context deadline exceeded": node-2's diagnosis
	// has "pool data through the cluster: context deadline exceeded". node-1's has no such line.
}
```

The tests that name the wait `every member is online` take its new name, `TestPowerOnRecordedModels` among them.

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga cluster poweron --help` names the pools and the members that aren't online.
- [ ] **Step 5: Commit** `cluster: Decide the kept list's edges`, then `cluster: Say what poweron's member wait waits for, and why a pool read failed`.

---

### Task 6: machines that stop with an interrupt, and one node's install

**Files:**
- Modify: `substrate/machine.go` (`Start`, `Stop`, `RestoreSystem`), `install/install.go` (`Options.Nodes`, `installNode`, `Ready`, `waitReady`), every caller of `Start`, `Stop` and `Ready` in `env`, `runtime`, `install` and `test/system`
- Test: `install/api_test.go`, `install/install_test.go`, `test/system/machine_test.go`

**Interfaces:**

```go
// package substrate

// Start starts the machine, its wait ended by ctx.
func (m *Machine) Start(ctx context.Context) error

// Stop shuts the machine down within grace, then stops it by force, each wait ended by ctx. A stopped machine is fine.
func (m *Machine) Stop(ctx context.Context, grace time.Duration) error

// RestoreSystem brings the stopped machine back to a snapshot, its root disk, TPM and firmware variables, and leaves its drive volumes as they are.
func (m *Machine) RestoreSystem(name string) error

// package install

// in Options
Nodes []string // the nodes to install, every node of the topology when nil

// Ready waits until a node answers on its IncusOS API and reports system_is_ready, step 6 of an install, with each request through wrap when it isn't nil.
func Ready(ctx context.Context, e *env.Env, node string, wrap func(http.RoundTripper) http.RoundTripper) error
```

- `Machine.Restore` is `RestoreSystem` and then each drive volume, as now.
- `installNode`'s first step restores with `RestoreSystem`, decision 11.
- `waitReady`'s errors don't name the node. `installNode` names it where it calls `waitReady`, and the runtime's `eachNode` names it for `Ready`, so an error names its node once.

- [ ] **Step 1: Write the failing tests.**

```go
// install/api_test.go
func TestReadyLogsItsRequests(t *testing.T) // a fake node that is ready: wrap saw GET /os/1.0, and Ready is nil

// install/install_test.go
func TestReadyNamesNoNode(t *testing.T) // readyDeadline 50ms, a node never ready: the error doesn't contain the node's name
```

`TestMachineLifecycle` passes `t.Context()` to `Start` and `Stop`, and a `Stop` given a cancelled context returns its error before the machine has stopped.

- [ ] **Step 2: Run `go test ./install/ ./substrate/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it,** and pass a context to every caller of `Start` and `Stop`: `env.Restore`, `install`, `runtime/power.go`, `runtime/layers.go`, the system tests.
- [ ] **Step 4: Run `just test`, `just system -run TestMachineLifecycle`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `substrate: Stop and start a machine within a context, and restore its system alone`, `install: Install some nodes, log Ready's requests and name a node once`, then `tests: Stop a machine with a cancelled context`.

---

### Task 7: `virga env stop` and `start` say what they wait on

**Files:**
- Modify: `runtime/power.go`, `runtime/operate.go` (`Request.Observed`), `runtime/export_test.go`
- Test: `runtime/power_test.go`

**Interfaces:**
- Consumes: `install.Ready` with a wrap, `Machine.Start` and `Stop` with a context, from Task 6.

```go
// FormedDeadline bounds how long virga env start waits for the nodes to say whether they are a cluster and for poweron's gates. Tests shorten it.
var FormedDeadline = 15 * time.Minute

// in Request
Observed *model.Cluster // the model to plan from, nil observes first

// formed waits until one of nodes answers clustered, true, or every one answers unclustered, false, printing the round's report whenever it changes.
func (r *Run) formed(ctx context.Context, nodes []string, deadline time.Duration) (bool, error)

// gatesHold holds when every gate of intent's plan on the model holds, and is their failures.
func gatesHold(modules []module.Module, intent op.Intent) model.Check
```

`StartEnv`, decisions 17 and 18:
1. Start the stopped machines, each with `ctx`.
2. `r.formed` with what is left of `FormedDeadline`. A round asks every node at once and ends as soon as one answers clustered, cancelling the others. Its report is the failures and the nodes that answered unclustered, each naming its node once. A changed report prints as `wait the nodes say whether they are a cluster: waiting, <report>`. A timeout's error is the last whole round's report, and the diagnosis is printed as now.
3. When clustered, `r.Wait` of `plan.Wait{Name: "the gates of <owner>.poweron hold", Check: gatesHold(r.modules, intent), Deadline: <what is left>}`, then the power-on as now.
4. `install.Ready` for every node, with `r.Transport`.

`StopEnv` passes the model `powerOff` observed as `Request.Observed`, decision 19. `Operate` with `Observed` doesn't observe before it plans.

- [ ] **Step 1: Write the failing tests.**

```go
// runtime/power_test.go
func TestFormedEndsARoundAtTheFirstClustered(t *testing.T) {
	// module.RequestTimeout 10s. nodes: node-1 at fake.Stalled(t), node-2 a clustered fake: true within 2s.
}
func TestFormedPrintsItsReportWhenItChanges(t *testing.T) {
	// SetInterval 10ms, deadline 100ms. node-1 refuses connections, node-2 answers unclustered:
	// the run's output has exactly one "waiting" line for the wait, naming node-1 once, and the error Is ErrTimeout and names node-1.
}
func TestGatesHold(t *testing.T) // an intent with gates "a" holding and "b" failing with "no list": the check's error is "gate b: no list"
func TestOperateUsesTheModelItIsGiven(t *testing.T) {
	// the world module counts its observations. Operate with Observed set and a plan of one step without Done:
	// one fewer observation than without it.
}
```

`export_test.go`'s `Formed` becomes a method wrapper with the nodes, `func (r *Run) Formed(ctx context.Context, nodes []string, deadline time.Duration) (bool, error)`.

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `runtime: Say what env stop and start wait on, and wait for poweron's gates`.

---

### Task 8: the faults and the lost nodes

**Files:**
- Create: `env/faults.go`, `fault/fault.go`, `cli/shell.go` (`virga env reinstall`)
- Modify: `env/layers.go` (`Restored`), `runtime/power.go` (`StartEnv`), `cli/env.go` (`env show`, the command list)
- Test: `env/faults_test.go`, `fault/fault_test.go`

**Interfaces:**

```go
// package env

// Lost are the nodes a fault destroyed, user.virga.lost, by name.
func (e *Env) Lost() ([]string, error)

// SetLost replaces the nodes a fault destroyed. None removes user.virga.lost.
func (e *Env) SetLost(nodes []string) error

// package fault

// Package fault does to a virtual cluster what an operator never would on purpose.

// Kill stops node's machine by force, as a power cut does, and records the node as lost.
func Kill(ctx context.Context, e *env.Env, node string) error

// Start powers a killed node on again with its disks as they were, and it is no longer lost. It refuses a node that isn't lost.
func Start(ctx context.Context, e *env.Env, node string) error

// Reinstall installs node again from its empty snapshot with its data drives as they were, and it is no longer lost.
func Reinstall(ctx context.Context, e *env.Env, node string, o install.Options) error
```

- `Restored` sets `user.virga.lost` to `""` in its update, decision 12.
- `Reinstall` is `install.Nodes` with `o.Nodes = []string{node}`, then `SetLost` without it.
- `StartEnv` takes the lost nodes out of what it starts, asks and waits for, and when there are any prints `env <name>: left down, lost: <nodes>. virga env reinstall <node> rebuilds one`.
- `virga env show` has `lost`, a list, empty when none.
- `virga env reinstall <node> [name]` takes the lock and runs `fault.Reinstall` with the release store and the run's log, then says `node <node> is installed at <release>, its data drives as they were. virga cluster join <node> joins it, with --wipe <node>:<drive> for a drive that holds its old pool`. A node the topology lacks is a usage error. Its help says that it destroys the node's system, a member's included, and lists the exit codes.

- [ ] **Step 1: Write the failing tests.**

```go
// env/faults_test.go
func TestLostValue(t *testing.T) // lostValue(["node-2","node-1"]) is `["node-1","node-2"]`, and lostValue(nil) is ""

// fault/fault_test.go
func TestFaultsRefuseANodeTheTopologyLacks(t *testing.T) // &env.Env{Name: "lab", Topology: topology.Reference()}: Kill, Start and Reinstall of "node-9" each fail naming node-9, with no project to reach
```

`Start`'s refusal of a node that isn't lost, `StartEnv` leaving a lost node down, `env show`'s lost nodes and a restore clearing them need a host, and the scenario proves them, Task 18.

- [ ] **Step 2: Run `go test ./env/ ./fault/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it.** Each fault checks the node against `e.Topology` before it reaches the project.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga env reinstall --help` lists its exit codes.
- [ ] **Step 5: Commit** `env: Keep the nodes a fault destroyed`, `fault: Kill, start and reinstall a node`, `runtime: Leave a lost node down at env start`, then `cli: Add env reinstall and show the lost nodes`.

---

### Task 9: `virga cluster remove`

**Files:**
- Create: `cluster/remove.go`
- Modify: `incusos/module.go` (`Observe`), `incusos/client.go` (`hops`), `cluster/state.go` (`Instance.Pools`, `State.Drivers`), `cluster/module.go` (`Operations`, `readLists`), `module/target.go` (`Target.Config`, `Target.ClientKeyFile`), `runtime/target.go` (`ForRemote`), `test/hooked/hooked.go`
- Test: `incusos/module_test.go`, `cluster/module_test.go`, `cluster/remove_test.go`, `cluster/hooks_test.go`, `runtime/target_test.go`

**Interfaces:**
- Consumes: `reach`, `answered`, `onlineMembers`, `isMember` from `cluster/join.go` and `cluster/checks.go`, `incusos.From(c)`: `Virtual`, and each node's `Unread` and `Route`.

```go
// package module, in Target
Config        string // the Incus client configuration a real cluster's remote is read from, "" for an environment
ClientKeyFile string // the file ClientKey was read from, "" when it is in no file

// package cluster, in Instance
Pools []string `json:"pools"` // the pools of its disk devices, by name

// package cluster, in State
Drivers map[string]Driver `json:"drivers"` // pool, then its driver

// package cluster, in State
Volumes       []Volume `json:"volumes"`                  // the custom volumes of the pools that aren't remote, by pool, project and name
VolumesUnread string   `json:"volumes_unread,omitempty"` // why a pool's volumes couldn't be listed

// Driver is a storage pool's driver.
type Driver struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"` // its volumes live off the members, as Incus's storage_supported_drivers says
}

// Volume is a custom volume on one member's local pool.
type Volume struct {
	Pool    string `json:"pool"`
	Project string `json:"project"`
	Name    string `json:"name"`
	Member  string `json:"member"` // the volume's location
}

// package cluster

// RemoveArgs are the arguments of virga cluster remove.
type RemoveArgs struct {
	Member string `arg:"member" help:"The member to remove"`
}

// Remover is a module that takes part in a removal.
type Remover interface {
	// RemoveMember adds what the module does once the member is out of the cluster.
	RemoveMember(p *plan.Plan, c *model.Cluster, a RemoveArgs)
}

// Remove removes a member that is lost for good.
var Remove = op.New(op.Spec[RemoveArgs]{
	Name:     "remove",
	Summary:  "Remove a member that's lost for good",
	Examples: []string{"virga cluster remove node-1", "virga cluster remove node-1 --dry-run"},
	// Description, Plan and TakesPart
})
```

The incusos observer's second pass, decision 27: after the `wg.Wait()` of `Observe`, the ports are those of `Fallback.Address` of every node read, sorted and without repeats. Each node of a real target that is `Unread`, and whose `endpoint` had no `Fallback`, gets a client of `Endpoint{Name: node, Fallback: <its host>:<port>}` for each port in turn, until one reads it. Its `Unread` otherwise ends with `, its fallback listener at <address>: <why>` for each. `hops` leaves out the direct route when `Address` is empty.

`ForRemote` sets `ClientKeyFile` where cliconfig reads the key: `""` when the remote's `TLS` holds it, `clientcerts/<remote>.key` of the configuration's directory when `HasRemoteClientCertificate`, else its `client.key`. A path that doesn't exist is `""`.

The plan, decisions 13, 14 and 26. `M` is the member.

| Gate | Holds when |
|---|---|
| `M is lost` | the plan's model has `M` as a member, and the live model either lacks it, or has it `Offline`, its Incus not answering and its incusos part `Unread`. It names what it found: `M isn't a member of the cluster`, `M is <status>, and a member that answers isn't lost`, `Incus answers at <address>, so M isn't lost`, `IncusOS on M answers by route <route>, so M isn't lost. Its Incus may only need a restart` |
| `the database keeps a majority without M` | the live model has a `Server`, and of the members whose roles have `database` or `database-leader`, `M` left out, more than half are `Online`. It says how many voters are left, how many are online and how many a majority needs |

| Entries, in order | `Do` | `Done` |
|---|---|---|
| step `remove M`, `Say` `remove M from the cluster by force, DELETE /1.0/cluster/members/M?force=1` | reaches the plan's online members, `DeleteClusterMember(M, true)`, `answered` | `M` isn't a member and the cluster is formed |
| step `repoint the client's remote off M`, only when the incusos part isn't `Virtual` | decision 14, with `a.Target.Config` and `a.Target.Name`. Says what it changed, or that the remote doesn't name `M`'s address | none |
| each `Remover`'s `RemoveMember` | | |

Postconditions: `M isn't a member`, and `no trusted certificate is named M`, which reads the trust store of the cluster part and fails while it wasn't read.

Notes, from the plan's model, decision 26:
- `the forced removal deletes the instances and custom volumes on M from the cluster, and the data of those on M's local pools with them:`, then a note per instance whose `Member` is `M`, by project and name: `<project>/<name> loses its data on pool <p>, ...`, `<project>/<name> keeps its volumes on pool <p>, ...`, or both joined by `, and `. Then a note per volume of `Volumes` whose `Member` is `M`, by pool, project and name: `custom volume <project>/<name> loses its data on pool <p>`, or `keeps its data on pool <p>` by the same rule. A pool that `Drivers` lacks or that isn't `Remote` is local.
- an instance with no pool: `<project>/<name> has no volume`
- no instance and no volume on `M`: `M has no instances and no custom volumes, so the forced removal deletes none`
- the part's instances unread: `the cluster's instances weren't read, so what the forced removal deletes is unknown: <why>`
- `VolumesUnread` set: `the custom volumes weren't all listed, so some the forced removal deletes may be missing here: <why>`, after the instances' notes

`test/hooked` gains `cluster.Remover` with the moment `remove <member>` and its `var _` line. `TakesPart` of `Remove` is `Remover`.

- [ ] **Step 1: Write the failing tests.** `formed(nodes(3), ...)` and the fixtures of `cluster/bootstrap_test.go`. `lost(c, "node-1")` sets node-1 `Offline`, its cluster node not answering and its incusos node `Unread`.

```go
// incusos/module_test.go
func TestObserveTriesTheFallbackPortOthersReport(t *testing.T) {
	// a real target, Earlier nil. node-2 a fake that answers and reports fallback listen address 127.0.0.1:<f>,
	// node-1's Incus address refusing connections and a fake IncusOS at 127.0.0.1:<f>: node-1 is read, its Route is fallback.
	// No node reporting an address: node-1 is Unread and nothing was sent to <f>.
	// A virtual target: no second pass, the fixed port is tried in the first, as now.
}

// cluster/module_test.go
func TestReadPoolsAndDrivers(t *testing.T) {
	// a fake member: instance a with root on pool local and a disk of pool linstor, b with root on local, c with no disk.
	// Pools: local (zfs), linstor (linstor). GET /1.0's storage_supported_drivers: zfs remote false, linstor remote true.
	// a's Pools are [linstor local], b's [local], c's empty, and Drivers are {local: {zfs, false}, linstor: {linstor, true}}.
	// local's volumes: custom backup at node-1, custom data at node-2, container a at node-1:
	//   Volumes are [{local default backup node-1} {local default data node-2}], and linstor's volumes weren't asked for.
	// local's volume list answering 500: VolumesUnread names local, and the instances and pools are read.
}

// cluster/remove_test.go
func TestRemovePlan(t *testing.T) {
	// lost(formed three, node-1), every member with the role database, node-2 database-leader:
	// gates "node-1 is lost", "the database keeps a majority without node-1", both hold. Entries: "remove node-1".
	// Posts: "node-1 isn't a member", "no trusted certificate is named node-1". Validate is nil.
	// The same with the incusos part not Virtual: "repoint the client's remote off node-1" after "remove node-1".
}
func TestRemoveGates(t *testing.T) {
	// node-1 Online:                                 "node-1 is lost" fails, contains "Online"
	// node-1 Offline and its Incus answering:        fails, contains its address
	// node-1 Offline, its Incus silent, its incusos part read by route fallback:
	//                                                fails, contains "fallback" and "restart", Review Focus 3
	// node-9, no such member:                        fails, contains "isn't a member"
	// node-1 and node-2 Offline:                     the majority gate fails, contains "1 of 2"
	// node-1 a standby, node-2 and node-3 voters:    the majority gate holds
	// the plan from lost(...), its gates on a live model without node-1: both hold, and "remove node-1" is Done
}
func TestRemoveNotesWhatItDeletes(t *testing.T) {
	// on node-1: default/db on local, default/ctl on linstor, default/mix on local and linstor, default/bare with no pool,
	// default/odd on pool gone, which Drivers lacks. default/web on node-2. Drivers: local zfs, linstor remote.
	// The notes, in order: the heading line, "default/bare has no volume", "default/ctl keeps its volumes on pool linstor",
	// "default/db loses its data on pool local", "default/mix loses its data on pool local, and keeps its volumes on pool linstor",
	// "default/odd loses its data on pool gone", then "custom volume default/backup loses its data on pool local", unused,
	// and "custom volume default/data loses its data on pool local", used by default/db. None names default/web,
	// or default/elsewhere, a custom volume on local at node-2.
	// No instance and no volume on node-1: one note, "node-1 has no instances and no custom volumes, so the forced removal deletes none".
	// VolumesUnread set: a note containing "may be missing" and the reason, after the instances'.
	// The part's Unread set: one note, containing "unknown" and the reason.
}
func TestRemoveStep(t *testing.T) {
	// a fake member: one DELETE /1.0/cluster/members/node-1?force=1. A 500 answer: the error IsFinal.
}
func TestRepointTheRemote(t *testing.T) {
	// a config.yml in a temp dir with remote home at https://10.0.0.11:8443 and https://10.0.0.12:8443,
	// last working https://10.0.0.11:8443, and a remote other. node-1 at 10.0.0.11:8443:
	// the saved file's home has https://10.0.0.12:8443 alone and no last working address, and other is as it was.
	// home at https://10.0.0.11:8443 alone, node-2 online at 10.0.0.12:8443: home's addresses are https://10.0.0.12:8443.
	// home not naming 10.0.0.11: the file is unchanged and Say says so.
	// The file at mode 0640: it is 0640 after, it is a new file (not os.SameFile with the old one), and the directory holds nothing else.
	// config.yml a symlink to a file in another directory: the link is still a link to it, and its target has the change.
}

// cluster/hooks_test.go
func TestRemoveHooks(t *testing.T) // hooked a and b (b after a): "a remove node-1" before "b remove node-1", both after "remove node-1"

// runtime/target_test.go
func TestForRemoteNamesItsConfig(t *testing.T) {
	// Config is the config.yml of the directory the configuration was loaded from, ClientKeyFile its client.key.
	// The remote with clientcerts/<remote>.crt and .key: ClientKeyFile is clientcerts/<remote>.key.
}
```

- [ ] **Step 2: Run `go test ./incusos/ ./cluster/ ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement the second pass, `Target.Config` and `ClientKeyFile`, the pools and drivers, `cluster/remove.go`,** then the hook in `test/hooked/hooked.go`.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga cluster remove --help` names `--dry-run` and the modules that take part.
- [ ] **Step 5: Commit** `incusos: Try the fallback ports the other nodes report`, `module: Name the files a real cluster's remote is read from`, `runtime: Give a remote's target its configuration and key file`, `cluster: Read each instance's pools, each pool's driver and the custom volumes of the local pools`, `cluster: Add remove`, then `tests: Take part in a removal`.

---

### Task 10: a spec carried out by a command

**Files:**
- Modify: `op/op.go`, `layer/key.go` (`data`)
- Test: `op/op_test.go`, `layer/key_test.go`

**Interfaces:**

```go
// in Spec[A]
Command string                       // the path of the external command that carries it out, in place of Plan, SPEC 7.1
Posts   func(a A) []model.NamedCheck // a command's postconditions, with Command only

// in Definition
Command() string // the external command that carries it out, "" when its plan does
```

Decision 4. An intent of a command spec plans only `p.Post` of each of `Posts(a)`, none when `Posts` is nil. Decision 5: `Layer.data` adds `Input{Name: "command " + path, Hash: <hex SHA-256 of the file>}` for each intent whose definition has a `Command`.

- [ ] **Step 1: Write the failing tests.**

```go
// op/op_test.go
func TestCommandSpec(t *testing.T) {
	// a spec with Command "./remove.sh" and Posts giving one check named "gone": Command() is "./remove.sh",
	// and the intent's plan has no gate, no entry and the post "gone".
	// op.New panics for Plan and Command, for neither, and for Posts without Command.
}

// layer/key_test.go
func TestKeyTakesACommand(t *testing.T) {
	// a layer whose intent's spec has Command, a script in a temp dir: its manifest has "command <path>",
	// and editing the script changes the key and Diff says "command <path> changed".
	// A path that doesn't exist: Wanted fails naming it.
}
```

- [ ] **Step 2: Run `go test ./op/ ./layer/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `op: Let a command carry an operation out`, then `layer: Key a layer on the executable of a command`.

---

### Task 11: a client configuration, `virga env shell` and `continue`

**Files:**
- Create: `runtime/client.go`
- Modify: `env/faults.go` (the pause), `cli/shell.go`, `cli/cli.go` (`exitCode`, a child's exit code)
- Test: `runtime/client_test.go`, `env/faults_test.go`, `cli/shell_test.go`, Task 18 for what needs an environment

**Interfaces:**

```go
// package runtime

// ClientConfig writes an Incus client configuration whose only remote, and its default, is t's cluster under t's name, in a new directory only this user can read. The caller removes dir.
func ClientConfig(ctx context.Context, t *module.Target, c *model.Cluster) (dir, remote string, err error)

// ClientEnv is this process's environment for a process that reaches the cluster through the configuration in dir: no INCUS_REMOTE, INCUS_CONF dir and INCUS_GLOBAL_CONF an empty directory in it.
func ClientEnv(dir string) []string

// package env

// ErrNotWaiting means no test waits on a person in the environment.
var ErrNotWaiting = errors.New("no test waits on the environment")

// Pause marks that a test waits on a person, user.virga.continue set to waiting.
func (e *Env) Pause() error

// Continue lets the test that waits on a person go on, user.virga.continue set to continued, and refuses with ErrNotWaiting unless one waits.
func (e *Env) Continue() error

// Continued reports whether virga env continue was run since Pause.
func (e *Env) Continued() (bool, error)

// Unpause removes user.virga.continue.
func (e *Env) Unpause() error

// continueFrom is what virga env continue sets user.virga.continue to, from what it holds.
func continueFrom(value string) (string, error)
```

`ClientConfig`, decisions 3 and 10:
- The remote's addresses: a real target's `Entries`. An environment's: `https://<Server.Address>` when the model has a `Server`, else the first node by name whose Incus answers `GET /1.0`.
- The server certificate: `t.ServerCertificate` when it is set, else `Environment.Certificate` of the server at the first address.
- `config.yml` through `cliconfig`, `client.crt`, `client.key` a symlink to `t.ClientKeyFile` when that is set, else the key at mode 0600, `servercerts/<remote>.crt`, and the empty directory `global`.

`virga env shell [name] [-- command...]` and `virga env continue [name]` go in `cli/shell.go`. Neither takes the lock. `shell` starts a run on the environment, observes once, writes the configuration, prints `INCUS_CONF names environment <name>'s cluster as remote <remote>` unless a command was given, runs the shell or the command with `ClientEnv`, removes the directory and exits with the child's exit code: a `childExit` error that `Run` returns as the code without an `Error:` line. `shell` refuses a missing command on a stdin that isn't a terminal before it connects. `continue` maps `ErrNotWaiting` to exit 2 and says that no test waits on the environment.

- [ ] **Step 1: Write the failing tests.**

```go
// runtime/client_test.go
func TestClientConfigOfAnEnvironment(t *testing.T) {
	// a target with Addresses {node-1: a formed fake}, Insecure, and a model whose Server.Address is node-1's:
	// cliconfig.LoadConfig(dir/config.yml) has DefaultRemote t.Name, the remote at https://<node-1>,
	// servercerts/<name>.crt is the fake's certificate, client.key is mode 0600 and dir is 0700.
	// With INCUS_GLOBAL_CONF=dir/global, the loaded config's remotes are t.Name and the static local alone.
}
func TestClientConfigOfARealCluster(t *testing.T) {
	// Entries two URLs, ServerCertificate set, ClientKeyFile a key in another temp dir: the remote has both addresses,
	// the pinned certificate, and no request was sent. client.key is a symlink to ClientKeyFile, Review Focus 2.
	// os.RemoveAll(dir): the key at ClientKeyFile is still there with its content.
}
func TestClientEnv(t *testing.T) {
	// INCUS_REMOTE=prod and INCUS_CONF=/home/x set in the test: ClientEnv(dir) has no INCUS_REMOTE,
	// INCUS_CONF=dir, INCUS_GLOBAL_CONF=dir/global, and PATH as it was.
}

// env/faults_test.go
func TestContinueFrom(t *testing.T) // "waiting" gives "continued". "", "continued" and "x" each give ErrNotWaiting, Review Focus 4

// cli/shell_test.go
func TestShellRefusesWithoutATerminal(t *testing.T) // env shell lab, stdin not a terminal, no command: exit 2, stderr names "-- <command>", no host was reached
```

A shell's exit code and its directory, and `continue` with no test waiting, need an environment, and the scenario's "by hand" part proves them, Task 18.

- [ ] **Step 2: Run `go test ./runtime/ ./env/ ./cli/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga env shell --help` shows `-- <command>` in its examples and its exit codes.
- [ ] **Step 5: Commit** `runtime: Write a client configuration for a cluster`, `env: Pause a test for a person and let it go on`, then `cli: Add env shell and env continue`.

---

### Task 12: carrying an operation out by a command or by hand

**Files:**
- Create: `runtime/carry.go`
- Modify: `runtime/operate.go` (`Request.By`, `Operate`), `runtime/run.go` (the event kinds), `cli/operation.go`
- Test: `runtime/carry_test.go`, `cli/operation_test.go`

**Interfaces:**
- Consumes: `ClientConfig`, `ClientEnv`, `env.Pause`, `Continued`, `Unpause`, `Definition.Command`.

```go
// Carrier carries an operation out in place of its plan's gates and steps, an external command or a person.
type Carrier interface {
	// Entry is the line the plan's listing has for it, "command <path>" or "by hand".
	Entry() string

	carry(ctx context.Context, r *Run, q Request, p *plan.Plan) error
}

// Command is an external command that carries an operation out, SPEC 7.1.
type Command struct {
	Path string
}

// ByHand is a person, who carries an operation out on the environment and runs virga env continue.
type ByHand struct {
	Env Pauser
}

// Pauser is where a test waits on a person, an *env.Env.
type Pauser interface {
	Pause() error
	Continued() (bool, error)
	Unpause() error
}

// pauseInterval is how often a test that waits on a person reads whether it may go on.
var pauseInterval = 2 * time.Second

// in Request
By Carrier // nil: the plan's gates and steps, or its spec's command
```

`Operate`, decision 2: the carrier is `q.By`, else `Command{Path: d.Command()}` when the intent's definition has one, else none and `Operate` runs as now. With a carrier:
1. A `Resume` is refused: `<name> is carried out by <entry>, which keeps no record to resume`.
2. Observe, unless `Observed` is given. `checkCluster` as now.
3. Plan from the model, `Validate`, and print its notes. No gate is evaluated and no step runs.
4. For a dry run, a real cluster: the header, `<entry>: to do`, and each postcondition `to check`. A dry run ends here.
5. `confirm` as now.
6. `carry`, then the postconditions as one wait named `postconditions` within `postDeadline`, each printed `ok`, then `operation <name>: done`.

`Command.carry`, decision 3: `ClientConfig` of the run's target and the model, the command with `exec.CommandContext`, stdin the intent's JSON, `ClientEnv` with `VIRGA_OPERATION` and `VIRGA_TARGET`, stdout and stderr read as decision 3 says, the directory removed by a `defer`. `<entry>: done` or `failed, <error>` prints at its end.

`ByHand.carry`, decisions 8 and 9: `Pause`, the runbook, the waiting line with the run's target's name, `Continued` every `pauseInterval` until it holds or `ctx` ends, then `Unpause` whatever its end. `by hand: done` prints once it continues.

The CLI's `operationCommand` names a spec's command in the help, `Carried out by the external command <path>, which gets its arguments as JSON on stdin. Virga checks its postconditions.` It needs nothing else: `Operate` picks the command.

- [ ] **Step 1: Write the failing tests.** The `world` module and `lab()` of `runtime/operate_test.go`. A script is written to `t.TempDir()`.

```go
// runtime/carry_test.go
func TestCommandCarriesItOut(t *testing.T) {
	// the script reads stdin into $DIR/args, prints {"message":"working"} and "not json", writes its environment to $DIR/env, touches $DIR/done.
	// The plan's post holds when $DIR/done exists. Operate with By: Command{script}: nil.
	// stdout has "command <script>: working" and "post <name>: ok" and "operation x.y: done". The run's log has "not json".
	// $DIR/args is the intent's JSON. $DIR/env has VIRGA_OPERATION=x.y, VIRGA_TARGET=virtual, INCUS_CONF=<a dir>,
	//   INCUS_GLOBAL_CONF=<that dir>/global and no INCUS_REMOTE, though the test set INCUS_REMOTE=prod. The INCUS_CONF dir is gone.
	// No record: the records list is empty. The plan's gate, which fails, wasn't evaluated: stdout has no "gate" line.
}
func TestCommandRefuses(t *testing.T) {
	// the script prints "member answers" on stderr and exits 2: the error Is ErrRefused,
	// contains "the command <script> refused: member answers", and the INCUS_CONF dir is gone.
}
func TestCommandFails(t *testing.T) // exit 3: the error contains "exit status 3" and the last stderr line, isn't ErrRefused, the dir is gone
func TestCommandInterrupted(t *testing.T) // the script sleeps, ctx cancelled after 100ms: Operate returns within a second, the dir is gone
func TestCommandOfASpec(t *testing.T)    // an operation whose spec has Command and no By: the command runs
func TestCarriedDryRun(t *testing.T)     // DryRun: the plan's note, "command <script>: to do", "post <name>: to check", the script didn't run
func TestCarriedResumeIsRefused(t *testing.T)
func TestByHand(t *testing.T) {
	// SetPauseInterval 10ms. A map-backed Pauser whose value starts as "continued", left from an earlier pause.
	// A plan with a gate "g", steps with Say "do a" and "do b", a wait "w" of 1m, a post "p". Operate with By: ByHand:
	// stdout has, in order, "check first: g", "1. do a", "2. do b", "3. wait until w, within 1m0s", "then Virga checks: p",
	// and "waiting for virga env continue lab". It still waits after 100ms, Review Focus 4.
	// The value is then "waiting". Set to "continued": Operate returns nil, and the value is "".
	// ctx cancelled while it waits: Operate returns the context's error, and the value is "".
}

// cli/operation_test.go
func TestCommandOperationHelp(t *testing.T) // a test module with a command operation: its help has "Carried out by the external command"
```

`export_test.go` exports `SetPauseInterval(t, d)`.

- [ ] **Step 2: Run `go test ./runtime/ ./cli/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `runtime: Carry an operation out by a command or by hand`, then `cli: Name a spec's command in its operation's help`.

---

### Task 13: the probe

**Files:**
- Create: `harness/probe/probe.go`, `harness/probe/image.go`, `harness/probe/main.go`
- Test: `harness/probe/image_test.go`, `harness/probe/main_test.go`

**Interfaces:**

```go
// Package probe is a small workload that proves data survived: a container with a marker on a volume.
package probe

// Probe is a container on a member with a volume that holds a marker.
type Probe struct {
	Node, Instance, Pool, Marker string
	// unexported: the target and the member's address it is reached at
}

// Check is what a scenario asks of a probe.
type Check func(ctx context.Context, p *Probe) error

// MarkerIntact holds when the probe's marker reads back as it was written.
var MarkerIntact Check

// Gone holds when the cluster has neither the probe's container nor its volume.
var Gone Check

// Start uploads the probe's image when the cluster lacks it, starts the probe on node, writes its marker and syncs it.
func Start(ctx context.Context, t *module.Target, c *model.Cluster, node string) (*Probe, error)

// Check fails the test when check doesn't hold.
func (p *Probe) Check(t testing.TB, check Check)

// image is the probe's image of the executable at path, and its fingerprint. It refuses a binary that isn't statically linked.
func image(path string, mtime time.Time) (data []byte, fingerprint string, err error)

// run is the probe's process, given its arguments: the container's init without any, write or read.
func run(args []string, stdout io.Writer) int
```

Decision 15. `Start`: `os.Executable()`, `image`, `t.Cluster(ctx, c)`, `GetImage(fingerprint)` and `CreateImage` with the tarball when it answers 404, the volume and the container on `node` with `UseTarget(node)`, start, then `exec /sbin/init write /data/marker <marker>` through `ExecInstance`, its return code checked. `MarkerIntact` execs `/sbin/init read /data/marker` through the member's own Incus and compares. `Gone` reads the container and the volume through the cluster and holds when both answer 404. The `init` of `main.go` calls `os.Exit(run(os.Args[1:], os.Stdout))` when `VIRGA_PROBE` is set and returns otherwise.

- [ ] **Step 1: Write the failing tests.**

```go
// harness/probe/image_test.go
func TestImageOfAStaticBinary(t *testing.T) {
	// go build with CGO_ENABLED=0 of a one-line main in a temp module: the tarball's entries are metadata.yaml,
	// rootfs/, rootfs/dev/ ... rootfs/data/ and rootfs/sbin/init with the binary's bytes, every one uid 0 with the mtime given.
	// metadata.yaml has architecture x86_64 on this host and creation_date the mtime. The same call gives the same fingerprint.
}
func TestImageRefusesADynamicBinary(t *testing.T) // /bin/sh: the error contains "CGO_ENABLED=0", Review Focus 5

// harness/probe/main_test.go
func TestWriteAndRead(t *testing.T) // run(["write", <tmp>/m, "abc"]) is 0, run(["read", <tmp>/m]) prints "abc" and is 0
func TestRunRefusesAnUnknownMode(t *testing.T) // run(["dance"]) is 2 and says what modes there are
```

`Start`, `MarkerIntact` and the init are proven by Tasks 17 and 18 on a virtual cluster.

- [ ] **Step 2: Run `go test ./harness/probe/`.** Expected: FAIL, the package doesn't exist.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `harness/probe: Add the probe`.

---

### Task 14: a named layer keyed by the test that took it

**Files:**
- Modify: `layer/layer.go` (`Named`, `IsNamed`, `Check`), `layer/key.go` (`NamedManifest`), `layer/code.go` (`Hasher.Tests`), `runtime/layers.go` (`SnapshotLayer`, `Ensure`, `Want.Named`), `cli/snapshot.go`
- Test: `layer/layer_test.go`, `layer/key_test.go`, `layer/code_test.go`, `runtime/layers_test.go`

**Interfaces:**

```go
// package layer

// Named declares a layer a test takes with c.Snapshot on below, which harness.Start restores and never builds. It panics on a zero below.
func Named(name string, below Layer) Layer

// IsNamed reports whether the layer is one a test takes.
func (l Layer) IsNamed() bool

// NamedManifest is the manifest of a named layer on below: its key is of its name, below's key and code, and its release is below's. Named made by the command line has no code.
func NamedManifest(name string, below Manifest, code []Input) Manifest

// Tests is one input per package the running test binary is built from, its test package's test files included, built with its tags. A binary that isn't a test, or can't tell its code, fails.
func (h *Hasher) Tests() ([]Input, error)

// package runtime

// in Want
Named *Named // Layer is a named layer, restored only by its whole key

// Named is a named layer as a test wants it.
type Named struct {
	Below string        // the layer it is taken on
	Code  []layer.Input // the test binary's, Hasher.Tests
}

// SnapshotLayer stops the environment and keeps it as the named layer on the layer it runs from, keyed with code, nil for the command line.
func (r *Run) SnapshotLayer(ctx context.Context, e *env.Env, l Layers, name string, code []layer.Input) error
```

Decision 16.
- `layer.Named` replaces today's function of that name, which becomes `NamedManifest`.
- `Check` refuses a named layer among the setup's layers: `layer <name> is one a test takes with c.Snapshot, and a setup lists only layers it builds`.
- `Tests`: the package is the build info's `Path` without its `.test`, the tags its `-tags` setting. `go list -test -deps -tags <tags> -json=<the fields listed now, and ForTest>` of that package, in `h.dir`. The generated `<pkg>.test` package is left out. The variant whose `ForTest` is the package and whose path starts with it is named `the tests of <pkg>`. Everything else is hashed as `listed` hashes it.
- `Ensure` with `Named`: `layer.Find(w.Known, w.Named.Below)` or a refusal. The manifest wanted is `NamedManifest(w.Layer, <below's wanted manifest>, w.Named.Code)`. The stored manifest of `w.Layer` with that key is restored. Otherwise, with `ReuseStale` the newest of its name is restored and what changed is said, from `Diff`. Otherwise it is refused: `layer <name> has no snapshot whose key matches in environment <env>: <what changed, or none was taken>. The test that calls c.Snapshot(t, "<name>") takes it, and VIRGA_REUSE_STALE=1 restores a stale one`. An environment that doesn't exist is refused the same way. Nothing below is built.
- `virga env snapshot create` passes nil code.

- [ ] **Step 1: Write the failing tests.**

```go
// layer/layer_test.go
func TestNamedLayer(t *testing.T) // Named("mine", Installed): IsNamed, Chain is empty, installed, mine. Check of [Named(...)] fails naming c.Snapshot

// layer/key_test.go
func TestNamedManifestTakesItsCode(t *testing.T) {
	// below with key "k": no code and code [a] give different keys, code [a] twice the same, and Diff of the two says "a is new".
}

// layer/code_test.go
func TestTestsOfAPackage(t *testing.T) {
	// a temp module with package p, p.go and p_test.go (with //go:build virga): newHasher on it with a build info whose
	// Path is "<module>/p.test" and whose -tags is "virga". Tests has "the tests of <module>/p".
	// Editing p_test.go changes that input's hash. A build info without the .test suffix: an error that says it isn't a test.
}

// runtime/layers_test.go
func TestRouteToANamedLayer(t *testing.T) {
	// stored mine at key K, wanted mine at K: restore it.
	// stored mine at K1, wanted K2: refused, naming c.Snapshot and VIRGA_REUSE_STALE. With reuseStale: restore K1, stale has what changed.
	// nothing stored: refused, "none was taken".
}
```

The route of a named layer is a function `routeToNamed(want layer.Manifest, stored []layer.Manifest, reuseStale bool) (*layer.Manifest, []string, error)` that `export_test.go` exports.

- [ ] **Step 2: Run `go test ./layer/ ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `layer: Declare a named layer and key it on the test that takes it`, then `runtime: Restore a named layer by its whole key`.

---

### Task 15: a scenario's lines, failures and refusals at its start

**Files:**
- Modify: `harness/harness.go`
- Test: `harness/harness_test.go`

**Interfaces:**
- Consumes: `Run.Target`, `Run.Diagnose`, `runtime.ErrTimeout`, `runtime.ErrStalled`, `layer.ErrUnknownCode`.

```go
// output is the run's writer, each call's lines going to the test that made it.
type output struct{ /* mu, w */ }

// to sends the run's lines to t's output until the call returns, then back to the test that called Start.
func (o *output) to(t testing.TB) (restore func())

// fail prints the diagnosis, unless a wait printed it already, and the shell command, then fails the test with err and the run's log.
func (c *Cluster) fail(t testing.TB, err error)
```

- `Start` refuses, before anything is reached, a zero `layer.Layer`, `harness.Start needs a layer, cluster.Clustered for one`, and a topology with a section for a module the setup lacks, `s.Topology.CheckModules`.
- An error of `Start` that `errors.Is(err, layer.ErrUnknownCode)` ends with `. VIRGA_REUSE_STALE=1 restores a stale snapshot whatever its key`.
- Every call of `Cluster` sends the run's lines to its own `t`, `Check` and `Eventually` included.
- `fail` calls `c.run.Diagnose` with `c.run.Target().Earlier`, or a model `c.run.Observe` gives when that is nil, unless `errors.Is(err, runtime.ErrTimeout)` or `runtime.ErrStalled`. Then it prints `virga env shell <env> opens a shell on its cluster` as a line of kind `env`, then `t.Fatalf("%v\nlog: %s", err, <log>)`. `Check` and `Eventually` fail through it.
- The cleanups' errors end with `. log: <the run's log>`.

- [ ] **Step 1: Write the failing tests.**

```go
func TestStartRefusesAZeroLayer(t *testing.T) // a fake testing.TB that records Fatal: it has "cluster.Clustered", and nothing was connected
func TestStartRefusesAnUnknownSection(t *testing.T) // a topology with a section "linstor", modules incusos and cluster: it names linstor
func TestOutputGoesToTheCall(t *testing.T) {
	// output given to two recording tests one after the other: each got only the lines written during its own call,
	// and a line after both returned went to the first test, the one that called Start.
}
```

The diagnosis and the shell line on a failure need a cluster to diagnose, and Task 18's "fails" step proves them with a `testing.TB` that keeps what it is given.

- [ ] **Step 2: Run `go test ./harness/`.** Expected: FAIL.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `harness: Send a call's lines to its test, and diagnose a failure`.

---

### Task 16: the rest of the harness

**Files:**
- Create: `harness/bind.go`
- Modify: `harness/harness.go`
- Test: `harness/bind_test.go`

**Interfaces:**
- Consumes: `runtime.Command`, `runtime.ByHand`, `Request.By`, `fault.Kill`, `Start`, `Reinstall`, `probe.Start`, `Run.SnapshotLayer`, `Want.Named`, `layer.Named`, `Hasher.Tests`, `op.OwnerOf`.

```go
// Command binds an operation to an external command, SPEC 7.1.
func Command(path string) Binding

// ByHand binds an operation to a person, who carries it out and runs virga env continue.
var ByHand Binding

// Do carries the operation out through its binding and checks its postconditions.
func (c *Cluster) Do(t testing.TB, i op.Intent)

// Refused expects the operation to be refused with nothing changed, and is its refusal.
func (c *Cluster) Refused(t testing.TB, i op.Intent) error

// Fails expects the operation to fail midway and is the unfinished operation. It fails the test for a bound operation.
func (c *Cluster) Fails(t testing.TB, i op.Intent) *Unfinished

// Unfinished is an operation that failed midway.
type Unfinished struct {
	ID  string // its record's
	Err error  // how it failed
	// unexported: the cluster and the operation's name
}

// Resume goes on with the operation with i, an intent of the same operation whose positionals are the record's.
func (u *Unfinished) Resume(t testing.TB, i op.Intent)

// Kill, Start and Reinstall are the faults of SPEC 5.9 on the cluster's node.
func (c *Cluster) Kill(t testing.TB, node string)
func (c *Cluster) Start(t testing.TB, node string)
func (c *Cluster) Reinstall(t testing.TB, node string)

// Probe starts a probe on node, with its marker written and synced.
func (c *Cluster) Probe(t testing.TB, node string) *probe.Probe

// Snapshot stops the cluster, keeps it as the named layer, keyed by this test binary's code, and starts it again.
func (c *Cluster) Snapshot(t testing.TB, name string)
```

Decisions 6, 7 and 16.
- `Start` keeps its bindings, its release store and its `layer.Hasher` in `Cluster`. A named `l` passes `Want{Layer: l.Name(), Named: &runtime.Named{Below: <its below's name>, Code: <Hasher.Tests>}}`, and its below has to be one of the setup's layers. A `Tests` that fails with `ErrUnknownCode` leaves `Code` nil, so only `VIRGA_REUSE_STALE` restores it.
- An operation's name is `op.OwnerOf(c.modules, i.Definition())`'s, else the test fails.
- The carrier: `runtime.Command{Path}` for `Command`, `runtime.ByHand{Env: c.env}` for `ByHand`, none without a binding.
- `Do` fails through `c.fail` on any error. `Refused` fails unless `errors.Is(err, runtime.ErrRefused)`. `Fails` fails for a bound operation, on success and on a refusal, then finds the record with `c.run.Records().Unfinished(c.run.Target().ID)`.
- `Resume` compares the positionals of `i.JSON()` with the record's last arguments, by `Definition.Args()`, and fails naming the one that differs. Then `Operate` with `Resume: u.ID`.
- `Reinstall` passes `install.Options{Store, Log: <the run's lines of kind install>, Wrap: <the run's transport>}`.
- `Snapshot`: `Tests`, `SnapshotLayer`, then `StartEnv`.

- [ ] **Step 1: Write the failing tests.**

```go
func TestBindingCarriers(t *testing.T) {
	// carrierOf(Command("x.sh"), env) is runtime.Command{Path: "x.sh"}, carrierOf(ByHand, env) is runtime.ByHand{Env: env},
	// carrierOf(nil, env) is nil.
}
func TestResumeKeepsThePositionals(t *testing.T) {
	// the record's last args {"node":"node-1","wipe":[]}: an intent with node node-2 is refused naming node, one with node node-1 and wipe [node-1:data] passes.
}
```

The calls on a cluster are proven by Task 18.

- [ ] **Step 2: Run `go test ./harness/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `harness: Add bindings, Do, Refused, Fails, the faults, the probe and Snapshot`.

---

### Task 17: the probe through a power-off, and the tests phase 4 left

**Files:**
- Modify: `justfile` (`system`), `test/system/layers_test.go`
- Test: the same

**Interfaces:**
- Consumes: `probe.Start`, `probe.MarkerIntact`, `runtime.ForEnv`, `module.Observe`, `runtime.FormedDeadline`.

`just system` runs `CGO_ENABLED=0 go test -tags system ...`, decision 15.

`TestLayers` gets, in its steps:
- **create:** after `cluster healthy`, a probe on node-2 from `probe.Start(t.Context(), runtime.ForEnv(e), <a model module.Observe gives>, "node-2")`, its marker checked. `t.Logf("SETTLED: the probe's image is %d bytes and took %s to upload", ...)`.
- **unknown layers,** a new step after create: `env create <other> --layer nosuch` exits 2, stderr names `nosuch` and `clustered`, and `env.Exists` of `<other>` is false. `env rebuild nosuch` exits 2 the same way, and the environment's keys are as before.
- **timeout,** a new step before start, right after stop: `runtime.FormedDeadline` 1 second for the step, put back with `t.Cleanup`. `env start` exits 1, stderr names `virga env stop --force`, stdout has a `diagnosis` line. Every machine runs afterwards.
- **stop:** the poweroff's note names `default/virga-probe-node-2` among the apps it stops, and `step stop the apps of priority 0: done`.
- **start:** `step start the apps of priority 0: done`, the probe's instance is `Running`, `p.Check(t, probe.MarkerIntact)`. This is the first power-on of an app on a virtual cluster, SPEC 15.2's `last_used_at` row.
- **named:** after `env snapshot create mine`, `env show`'s layer is `mine` with mine's key. `env snapshot list` adds no run directory, Task 3.

The start step's wait is `every member is online and answers for its pools`, Task 5.

- [ ] **Step 1: Write the steps.**
- [ ] **Step 2: Run `just system -run TestLayers`.** Expected: PASS in about 25 minutes. Read a failure against these before changing code:
  - `probe.Start` fails creating the container: report Incus's error. A rootfs without a directory LXC needs is the likely cause, decision 15 lists the ones it has.
  - the marker's write fails with a permission error: the volume isn't shifted for the unprivileged container. Report it with the volume's config, don't make the container privileged.
  - `stop` stops the probe by force after its timeout: the probe didn't exit on `SIGPWR`. Report the stop's line.
  - `start` leaves the probe stopped as started since the power-off: Incus changed `last_used_at` outside a start, SPEC 15.2. Stop and report both values.
- [ ] **Step 3: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 4: Commit** `tools: Build the system tests statically, for the probe`, then `tests: Power the probe off and on, and time out env start`.

---

### Task 18: the proof, a node lost and rebuilt

**Files:**
- Create: `test/system/lose_test.go`, `test/system/testdata/remove.sh`, `test/models/lost.json`, `test/models/removed.json`
- Modify: `cluster/recorded_test.go`
- Test: the same

**Interfaces:**
- Consumes: everything above, through `harness`, `fault`, `probe` and `cli.Run`.

```go
// recorder is a testing.TB that keeps its lines and its failure, for a call that has to fail.
type recorder struct {
	testing.TB
	out    bytes.Buffer
	failed string
}

func (r *recorder) Output() io.Writer
func (r *recorder) Fatalf(format string, args ...any) // keeps the text, then runtime.Goexit
func (r *recorder) Fatal(args ...any)

// recording runs call with a recorder in a goroutine of its own and is the recorder once call ends.
func recording(t *testing.T, call func(tb testing.TB)) *recorder
```

Where the steps below read a call's output, it is the `out` of a `recording` of the call, whose `failed` is empty unless the step says it fails.

`remove.sh` reads the member from stdin with `sed`, takes the remote from `incus remote get-default`, prints `{"message":"removing <member> from <remote> for $VIRGA_OPERATION on a $VIRGA_TARGET cluster"}`, then `incus cluster remove --force --yes "<remote>:<member>"`. It passes `shellcheck`.

`TestLoseANode` has the reference topology under the test's name, `VIRGA_ENV` set to it, the modules `incusos` and `cluster`, and the layer `cluster.Clustered`. Its parts are subtests in this order, each `if !t.Run(...) { t.FailNow() }`. The first three each have their own `harness.Start`, so each releases the lock when it ends.

```go
func TestLoseANode(t *testing.T)

// plan: c := harness.Start(t, setup, cluster.Clustered, nil), then steps that share c, each a t.Run:
//   probe:     p := c.Probe(t, "node-2"), own := c.Probe(t, "node-1"), both p.Check(t, probe.MarkerIntact).
//   kill:      c.Kill(t, "node-1"), timed. c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline)).
//              t.Logf("SETTLED: node-1 was Offline %s after its kill", ...). cli.Run "env show <env> --format json": lost is [node-1].
//   answers:   c.Start(t, "node-1"). c.Eventually(t, cluster.MemberIs("node-1", cluster.Online)).
//              err := c.Refused(t, cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})): it contains "Online".
//              fault.Start(t.Context(), c.Env(), "node-1") fails, saying node-1 isn't lost.
//   fails:     r := recording(t, func(tb testing.TB) { c.Check(tb, cluster.MemberIs("node-1", cluster.Offline)) }):
//              r.failed names node-1 and the run's log, r.out has a diagnosis line and "virga env shell <env>".
//   remove:    c.Kill(t, "node-1"), c.Eventually Offline, recordModel lost.json.
//              t.Logf("SETTLED: ...") whether the trust store, read through node-2, has a certificate named node-1.
//              c.Do(t, cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})): its output has the note
//              "default/virga-probe-node-1 loses its data on pool <the probe's pool>" and "custom volume default/virga-probe-node-1
//              loses its data on pool <the probe's pool>", before its first step. c.Eventually(t, cluster.Healthy).
//              recordModel removed.json.
//   reinstall: c.Reinstall(t, "node-1"), timed. install.Ready of node-1 is nil, env show's lost is empty,
//              and node-1 isn't a member. t.Logf("SETTLED: the reinstall of node-1 took %s", ...).
//   rejoin:    u := c.Fails(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1"})): u.Err contains "--wipe node-1:data" and ":import-pool".
//              u.Resume(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:data"}})).
//              c.Eventually(t, cluster.Healthy).
//   marker:    p.Check(t, probe.MarkerIntact) with p.Node node-2. own.Check(t, probe.Gone): on plain ZFS node-1's own data went with the wipe.
//
// command: c := harness.Start(t, setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.Command("testdata/remove.sh")}):
//   its log has "layer clustered: restored". c.Kill node-1, Eventually Offline, c.Do remove node-1: the output has
//   "command testdata/remove.sh: removing node-1 from <env> for cluster.remove on a virtual cluster" and "post node-1 isn't a member: ok".
//   c.Eventually(t, cluster.Healthy). node-1 stays lost.
//
// by hand: c := harness.Start(t, setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.ByHand}):
//   the project has no user.virga.lost, though "command" left node-1 lost: the restore cleared it.
//   cli.Run "env continue <env>": exit 2, "no test waits".
//   cli.Run "env shell <env> -- sh -c 'echo \"$INCUS_CONF\"; incus remote get-default; exit 3'": exit 3,
//   its first line a directory that no longer exists, its second <env>, Review Focus 2.
//   c.Kill node-1, Eventually Offline. A goroutine, the person: polls the project until user.virga.continue is "waiting",
//   runs cli.Run "env shell <env> -- incus cluster remove --force --yes <env>:node-1": exit 0, then cli.Run "env continue <env>": exit 0.
//   c.Do remove node-1 returns: its output has "check first: node-1 is lost", "1. remove node-1", "then Virga checks:",
//   and "by hand: done". The project has no user.virga.continue. c.Eventually(t, cluster.Healthy). node-1 stays lost.
//
// env start: the lock is free. cli.Run "env stop <env>" exits 0, then cli.Run "env start <env>" exits 0 and its output has
//   "left down, lost: node-1". node-1's machine doesn't run, and cluster.Healthy holds on a model module.Observe gives.
```

`TestRemoveOnRecordedModels` in `cluster/recorded_test.go`: remove's plan from `lost.json` has both gates holding and `remove node-1` not done. The same plan on `removed.json` has both gates holding, the step done and both postconditions holding. A plan from `removed.json` refuses with `node-1 isn't a member of the cluster`.

- [ ] **Step 1: Write the system test and the script.**
- [ ] **Step 2: Run `VIRGA_RECORD=test/models just system -run TestLoseANode`.** Expected: PASS in about 45 minutes, most of it the first build of `clustered`, the reinstall and the two restores. Read a failure against these before changing code:
  - `kill` never sees node-1 `Offline` within 5 minutes: report what the members say of it. Incus marks a member offline after its heartbeats stop, about 20 seconds by default.
  - every observation after the kill takes about 30 seconds: the incusos observer's three routes to node-1 each wait out a dial. Report the log's request times, this phase doesn't change those routes.
  - `remove`'s postcondition finds a certificate named node-1: the forced removal left it, decision 13. Stop and report. The fallback is a step after `remove M` that deletes it, as join's clear step does.
  - `rejoin`'s join succeeds without `--wipe`: IncusOS created the pool over the old one. Stop and report the drive's storage as the node shows it, since SPEC 6.3's drive rule rests on that failure.
  - `rejoin` fails on something other than the pool: report the node's answer. A reinstall that restored the drive too would leave nothing to fail on, decision 11.
  - `own.Check(t, probe.Gone)` fails: the forced removal left node-1's container or volume in the cluster's database. Stop and report them as Incus lists them, SPEC 6.3's removal says nothing of them yet.
  - `by hand` hangs: the person's poll never saw `waiting`. Report the project's keys.
  - the three nodes need about 12 GiB. A node that stops during an install with the host short of memory isn't a bug in this phase.
- [ ] **Step 3: Write `TestRemoveOnRecordedModels`,** then run `go test ./cluster/`. Expected: PASS.
- [ ] **Step 4: Run `just system`,** every system test. Expected: PASS.
- [ ] **Step 5: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 6: Commit** `tests: Lose a node, remove it, rebuild it and join it again`, `tests: Record a model with a member lost and one with it removed`, then `cluster: Test remove on recorded models`.

---

### Task 19: the record of the phase

**Files:**
- Modify: `docs/SPEC.md` (sections 5.5, 5.6, 5.7, 5.8, 5.9, 6.1, 6.2, 6.3, 7.1, 7.2, 9, 10.1, 10.2, 11, 14, 15.2, 15.3)

- [ ] **Step 1: Record the decisions** in `docs/SPEC.md`, each where its subject is:
  - 5.5 "Observing": the core reads every candidate at once and takes the first member that answers, decision 1.
  - 5.6: a carried operation writes no record, and what its run does, decision 2. `Request.Observed` isn't the spec's, leave it out.
  - 5.7: a named layer a test takes, `layer.Named`, its key with the test binary's code, what `harness.Start` and the command line do with it, decision 16. A command spec's executable in a key, decision 5. The sentence about phase 5 goes.
  - 5.8: the table's `user.virga.continue` holds `waiting` and `continued`, decision 8, and `user.virga.lost` is cleared by a restore, decision 12. `virga env start` waits for poweron's gates and leaves the lost nodes down, decisions 12 and 17. `virga env create` checks the name inside the lock, decision 20.
  - 5.9: what each fault does, and that an install restores the machine alone, decision 11.
  - 6.1: a spec's `Command` and `Posts`, decision 4. The sentence about phase 5 goes.
  - 6.2: the route table's fallback row and the bullet on a real node's listener take the second pass, decision 27. The cluster part's reads list each instance's pools, each pool's driver and the custom volumes of the local pools, decision 26.
  - 6.3 remove: the two gates as decided, decision 13, IncusOS answering by its fallback listener among them, the notes of what the forced removal deletes, instances and custom volumes, decision 26, with the schema's cascade from `nodes` to `storage_volumes` and the rehearsal of 2026-12-14 that showed LINSTOR's volumes survive and local ones don't, the step's request, the repoint and its write beside the file, decision 14, the hook `Remover`, and what the scenario settled about the certificate. poweron: the wait's name, decision 22, the kept list's edges, decision 21, the stops and starts of apps, decision 23.
  - 7.1 "External commands": decision 3, the line on stdout, the directory, the key a symlink where it is a file, and the directory's removal.
  - 7.2: the row on a remote's addresses, decision 1.
  - 9: `virga env shell [name] [-- command...]`, `continue` and `reinstall`, decision 10.
  - 10.1: `Refused` returns the refusal, `Resume(t, intent)`, decision 7. Bindings apply to the calls and not to builds, decision 6. `c.Snapshot` starts the cluster again, and a named layer is given to `harness.Start` as `layer.Named`, decision 16. The probe as decision 15 builds it, and that the system tests build with `CGO_ENABLED=0`. The runbook's lines, decision 9.
  - 15.2: the `last_used_at` row's last sentence says what Task 17 saw.
  - 15.3: a row for `Resume(t, intent)` if DESIGN.md has the bare arguments, and one for the candidates read at once.
- [ ] **Step 2: Give the deferred items a home** in section 14:
  - Phase 10 "Delivers": a layer's build through bindings, so its scenarios' poweroff and poweron run the configuration's scripts, decision 6.
  - Every finding a review of this phase defers, each in the phase where the code it touches first matters, with the test that proves it.
- [ ] **Step 3: Write what was settled.** Section 14's phase 5 gets a "Settles" with what the system tests logged: how long a killed member took to show `Offline`, whether the trust store kept a certificate of the removed member, how long the reinstall took, the probe image's size and upload time, and whether the probe's power-off and power-on held up the `last_used_at` assumption. Its "Proven by" names the test and the step for each proof, as the phases before do, and the first line of its "Delivers" items that are done go as they did for phase 4.
- [ ] **Step 4: Update the status.** Section 10.2 gets a paragraph on what `TestLoseANode` costs and that `just system` builds statically, from Task 18's run. Section 11's first line names phase 5, and its `remove` row gets the date under "Decide tests" and "yes" with the date and the release under "Virtual cluster". "Real hardware" stays empty.
- [ ] **Step 5: Run `just check`.** Expected: exit 0.
- [ ] **Step 6: Commit** `docs: Record what phase 5 decided and settled`.

---

## Proof

Phase 5 is done when `just check`, `just test` and `just system` pass on the workstation and section 14's proofs map to these:

| Proof in SPEC 14 | Where |
|---|---|
| a probe's marker is on a member that survives | `TestLoseANode`, "plan", its "probe" and "marker" steps |
| a node is killed, started again it answers and the removal is refused, killed again it is removed | "plan", its "kill", "answers" and "remove" steps, and `TestRemoveGates`, `TestRemoveOnRecordedModels` |
| the node is reinstalled, a rejoin without `--wipe` fails on the old pool's label and offers both ways out, and resumes with `--wipe` | "plan", its "reinstall" and "rejoin" steps |
| the marker on the surviving member is intact | "plan", its "marker" step |
| the kill, the removal and its postconditions pass again bound to a test script and once by hand | `TestLoseANode`, "command" and "by hand", and `TestCommandCarriesItOut`, `TestByHand` |
| on plain ZFS the lost node's own data is gone with the wipe | "plan", its "probe" and "marker" steps, `probe.Gone` of node-1's probe |
| a power-off stops the probe and the power-on starts it again with its marker intact | `TestLayers`, "stop" and "start" |

The lost list: `TestLoseANode`'s "kill" and "reinstall" steps, its "by hand" part for the restore that clears it and its "env start" part for a lost node left down. The fixes to power and layers: `TestStopPassesOverAGoneApp`, `TestStartCountsARunningApp`, `TestStartTriesWithinItsDeadline`, `TestPowerOnAllStoppedTakesAnOfflineMembersApps`, `TestDiagnoseGivesWhyAPoolReadFailed`, `TestKeepTypedNilRemoves`, `TestAfterChange`, `TestFormedEndsARoundAtTheFirstClustered`, `TestEnvCreateRace`, `TestRouteToANamedLayer`, and `TestLayers`' "timeout" and "unknown layers" steps.
