# Phase 7: The Adapter Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The installed `virga` builds and runs a repository's own `virga/` directory, `virga init` creates one with a passing scenario, `virga test` runs its scenarios, `virga incusos media` builds a real node's install image, and bootstrap forms a real cluster from a topology and adds its remote, with the fixes section 14 lists for operations, layer keys and people's own shells, remotes and keys.

**Architecture:** A new engine package `adapter` finds a `virga/` directory, builds it with the go tool and scaffolds one. `cmd/virga` becomes the launcher: it execs the build of the directory it finds and otherwise runs its own setup. A topology gains what real hardware needs, a node's address and the rest of IncusOS's seeds, and a target can be built from it before a remote exists. `op` gains two things a module can declare: a command that reaches no cluster, which `media` is, and a read an operation makes once per run before it plans, which the update's offer becomes. The fixes come first, package by package, since the adapter and real topologies rest on them.

**Tech Stack:** Go 1.26.12, `github.com/lxc/incus/v7` (`client`, `shared/api`, `shared/cliconfig`), `github.com/lxc/incus-os/incus-osd/api` with `seed` and `images`, `github.com/spf13/cobra`, `os/exec` for the go tool. Two dependencies become direct: `golang.org/x/sys` (BSD-3-Clause) for the macOS holder and `github.com/smallstep/pkcs7` (MIT) for the index's signature. Both are in the module graph already.

**Spec:** `docs/SPEC.md` section 14 "Phase 7: the adapter", which draws on sections 5.2, 5.4 "The medium", 5.5 "The core", "Observing" and "What a module keeps", 5.6 "Waits", "Steps" and "The operation record", 5.7, 6.2, 6.3 "`virga cluster bootstrap`", "`virga cluster poweron`" and "Its part in the reboot", 7.1, 7.2, 8.1, 8.2, 9 and 10.1. Read the sections a task names before it. Where this plan and the spec differ, the spec is right, stop and say so, except for the decisions below, which Task 29 writes into the spec.

## Global Constraints

- Module path `hosaka.cc/virga`. This phase adds one package, `adapter`, part of the engine.
- Work on the branch the execution lanes below give a task, never on `main`.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. `test/lint/licenses.sh` checks it.
- **Name the remote in every incus command,** `virga:` for test machines. This workstation's default remote is a production cluster.
- **Nothing of this phase is run against a real cluster.** No command with `--cluster`, by an executor or by anyone on the executor's behalf, never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. What a real cluster would meet is proven on the fakes of `internal/fake` and on client configurations in a temporary `INCUS_CONF`.
- The engine imports no module. `incusos` and `cluster` are imported by `cmd/virga`, by each other's public parts and by `test/` only. `cluster` imports `incusos`, never the other way. A module never imports cobra. `test/lint/engine-imports-no-module.sh` enforces it. `adapter` is engine code, and the Go source it writes for `virga init` is text, not an import.
- Operations and observers never use the incus-agent, SPEC 7.2.
- A plan is a pure function of the model and the arguments, SPEC 5.6. A plan function reads no clock, file or network. What an operation needs beyond the observation it reads through `Spec.Observe`, Task 16.
- A gate has to pass on what its own operation already did. Where the live model can't tell, a gate reads `Plan.Began`.
- A step's `Do` marks an error the cluster answered with `plan.Final`. Any other error is left to `Done`.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed, 3 from `virga operation wait` alone. A refusal is `cli.refusal`, `cli.usage` or an error that wraps `runtime.ErrRefused`.
- The model, the records and the environment's project hold no secrets. Only `virga incusos media` reads a node's `hardware`, decision 9.
- Exact values: the seed partition is the raw image's second, labelled `seed-data`, 100 MiB, at byte 2148532224 in upstream's layout. A seed file is `<name>.yaml`. Upstream's root is `CN=Incus OS - Root E1, O=Linux Containers`, SHA-256 fingerprint `10:D0:90:00:12:CF:8E:60:E0:23:B4:C2:96:32:57:63:59:63:9F:F9:F2:53:24:68:4C:74:4C:8A:0C:EC:8D:47`. The scenarios' build tag is `virga`. The launcher's builds are in `<cache>/virga/builds/<hash>/`.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `tests:` for `test/`, `tools:` for `mise.toml`, `justfile` and `test/lint`, `go.mod:` for `go.mod` and `go.sum`, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit a package before the tests of another package that use it.
- Unit tests only where logic is pure, a fake HTTP server is enough, or a temporary directory is. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`. Keep Bash output small: `go test` through `grep -E '^(FAIL|ok|---)'`, system tests in the background with their log in a file.

## Execution lanes

Tasks 1 to 20 are fixes, and they split into two lanes that run at once. Tasks 21 to 29 build on both and run after.

| Lane | Tasks | Branch | Where |
|---|---|---|---|
| A | 9 to 17 | `phase-7-lane-a`, from `main` | a worktree of its own |
| B | 1 to 8, then 18 to 20 | `phase-7-lane-b`, from `main` | a worktree of its own |
| after both | 21 to 29 | `phase-7-adapter` | the main checkout, once both lanes are merged into it and `just system` has passed |

- **Each lane** runs its tasks in order and ends with its own final review of the lane's whole branch. Make each worktree with superpowers:using-git-worktrees.
- **`phase-7-adapter`** is branched from `main`, and each lane is merged into it once its final review has passed. `just check` and `just test` pass on it after the second merge.
- **A lane runs `just check` and `just test`, never `just system`.**
- **`just system` runs on `phase-7-adapter` right after the second merge,** in the main checkout, in the background with its log in a file. The source is left alone while it runs, since the tests key their layers from it, so Task 21 starts only once it has passed. A failure is fixed on `phase-7-adapter` in a commit of its own, with its ruling in the ledger, and the run passes before Task 21 starts. Task 28 runs the suite again once tasks 21 to 27 are in.

The lanes meet in three places, where the second merge needs a look:

- **`runtime/operate.go` and `runtime/operate_test.go`.** Task 2, lane B, changes `loadRecord`. Task 16, lane A, changes `Operate`. Keep both.
- **`go.mod` and `go.sum`.** Task 1, lane B, makes `golang.org/x/sys` a direct requirement. Task 15, lane A, does the same for `smallstep/pkcs7`. Keep both and run `go mod tidy`.
- **`cluster/`.** Task 4, lane B, turns `restartStep` into `restartRemedy` in `cluster/poweron.go` and changes `cluster/poweron_test.go`. Tasks 9 to 11, lane A, change `everyMemberAnswers` and `startApp` in the same two files, and the rest of the package. Keep both.

No other file is in both lanes. A task that finds it needs a file of the other lane's stops and says so.

## Decisions this plan makes

The spec leaves these open, or says something the code can't do as written. Task 29 records each in SPEC.md.

1. **The launcher's rebuild check is Go's own build cache.** This settles section 14's first question. The launcher runs `go build` on every start and the go tool decides what is stale, which covers the directory's packages, `go.sum`, the Go version, a replaced local module and a `go.work` workspace with no second copy of Go's rules. The layer hasher can't stand in: it hashes only the module the running binary was built from, passes no tags and leaves out `GOOS`, `GOARCH` and `go.mod`. `<hash>` in `<cache>/virga/builds/<hash>/` is the first 16 hex characters of the SHA-256 of the directory's absolute path with symlinks resolved, one build per directory. A build is taken under a lock file beside it, so two commands started at once don't write one binary. The directory and the binary are mode 0700, since the embedded topology can carry a network seed's secrets, a WireGuard key or a proxy's password. A `go build` of `cmd/virga` with nothing changed takes 0.09 s on the reference machine.
2. **A `virga/` directory is one whose `go.mod` isn't Virga's own.** The search goes up from the working directory and passes over a directory named `virga` that has no `go.mod` or whose module path is `hosaka.cc/virga`, which is what a Virga checkout cloned as `virga` is.
3. **The launcher tells the build where its source is,** with `VIRGA_DIR`, the directory's absolute path. `virga.Run` keys layers there, `layer.NewHasher(dir)`, so a `virga` started in the repository's root is still in its source. `virga test` runs there.
4. **A command spec's relative path resolves against `VIRGA_DIR`,** for its key and its run, and against the working directory when the variable is unset, as under `go test`, where the two are the same for the root package. This settles section 14's third question. The command still runs in the process's working directory.
5. **`virga test` and `virga init` are commands of the tree,** so help lists them. `test` and `init` join the names a module can't have. `virga test` is `go test -tags virga -count=1 -p 1 -timeout 120m -v <flags> ./...` in `VIRGA_DIR` with `CGO_ENABLED=0`, its flags after `--` given to `go test`, and its exit code go's. Without a `virga/` directory it refuses and names `virga init`.
6. **`virga init` embeds the topology.** The `main.go` it writes has `//go:embed topology.yaml` and `topology.MustParse`, since a file path would resolve against wherever `virga` was started. SPEC 10.1's `topology.MustLoad("topology.yaml")` becomes that. It requires Virga at the launcher's own version, or with `--virga <checkout>` replaces it with a checkout, which a launcher built from a checkout needs.
7. **A real node has an `address`.** `topology.Node.Address` is where its Incus answers, a host or `host:port`, port 8443 when none. A topology is real when every node has one, and one that addresses some nodes and not others is refused. A virtual cluster ignores it. Bootstrap sets the founder's `cluster.https_address` from it, so it is also the address members reach each other at.
8. **`hardware` holds six seeds,** each as IncusOS's own seed type: `install`, `network`, `update`, `provider`, `services` and `applications`. `media` writes `update.yaml`, `provider.yaml` and `services.yaml` only when `hardware` has them. `applications.yaml` lists `incus` and then `hardware`'s applications, none twice. A real node needs both: OVN's settings differ per node, and some applications are tied to the hardware, `gpu-support` for an integrated GPU. A module's applications, `incus-linstor` for one, stay with phase 9. The network seed's `dns.hostname`, `dns.domain` and `time.timezone` are filled from the node's name and the topology where the seed leaves them empty.
9. **`hardware` never leaves `media`.** This decides section 5.5's open line. `Topology.WithoutHardware()` is what the CLI and the harness hand to everything else, so no seed reaches the model, a record, a layer's key or an environment's project. The reference topology has none, so its keys don't change.
10. **Only an operation that forms a cluster takes a `--cluster` the client lacks.** `op.Spec.Forms` marks bootstrap. For it, and for the resume of a record whose cluster is `remote:<name>`, the target is built from the topology, `runtime.ForTopology`. Every other command refuses an unknown remote as today.
11. **A real node isn't verified before its cluster is formed.** Its certificate is one it made at first boot and nothing vouches for it, as section 6.2 says of a virtual node. Virga presents the client's certificate, and step 6 pins the cluster's certificate as the founder presents it. A person on the nodes' network could read a join token, which SPEC 12 says. The node's console shows no certificate fingerprint, so one in the plan's header would give the operator nothing to compare at first contact.
12. **A real bootstrap keeps its name for its whole run.** This settles section 14's second question. A target built from a topology has the identity `remote:<name>`, so its record and what its steps keep stay under one name while the cluster forms. Step 6 moves what was kept to the cluster's fingerprint, where every later run looks. A run through the remote also refuses while a record under `remote:<name>` is unfinished.
13. **`media` finds the seed partition in the image's GPT.** It reads the second entry, checks its label is `seed-data`, writes the tar at its first sector and refuses a tar larger than the partition, which upstream's tool doesn't check. It takes `--architecture`, the workstation's by default, since a Mac builds media for other machines.
14. **The index's signature is verified in Go,** with `smallstep/pkcs7`, against upstream's root, which Virga embeds as Operations Center does. Upstream itself runs `openssl`, and a workstation needn't have it. Virga checks the chain to the root and not the update CA below it, as Operations Center does. A provider with its own `update_ca` doesn't verify, so its offer is unread and the update stages only. A virtual cluster's index, the mirror's, stays unverified: it is upstream's own bytes or a test's. Checked by hand on 2026-12-22: the root's SHA-256 is the one of the Global Constraints, the live `index.sjson` verifies against it, and its chain is Root E1, Update E1, Update 2026 E1, the signer valid until 2027-10-20.
15. **An operation reads what it needs once per run through `Spec.Observe`.** The runtime calls it on the run's first observation, a resume's included, before the gates. The update's offer moves there, so no other observation reads an index.
16. **A reboot is told by the boot's id.** A node's part gains `boot_id`, the journal's `_BOOT_ID`, one more read per node. Two models that both have it compare ids, which no clock can fake. Without it the comparison is the one of section 6.2.
17. **The evacuation is waited for as long as it runs.** `rebootDeadline` bounds the asking, and the wait on Incus's operation ends with the operation or the run. The restore waits the same way. A resume that finds the member `Evacuating` waits for that evacuation and doesn't ask again.
18. **A check has ended** when `last_check` moved and the node says `in_progress` is false, or, on a node that doesn't report it, its status is none of the ones incus-osd shows while a check runs. Virga reads `in_progress` and `os_status` itself, since the vendored struct lacks them and upstream's `bool` can't tell false from absent.
19. **The roll's check comes after the restore,** as a wait `<member> runs <release>` that fails at once on another release. The member is `Online` and whole when the roll stops.
20. **The pools are read before the lists, each within its own 30 seconds,** so the cluster module's part takes 60 seconds at worst. The part gains `pools_unread`.
21. **A stopped instance has its own line in the evacuation's notes.** The volume lookup can only be tested where it is decided, at the observation, so `TestFixedBy` holds its decide tests.
22. **The layer hasher follows the build, not the process.** A workspace module the build info has at a released version means the build ran without the workspace, so `go list` runs with `GOWORK=off`. A `(devel)` dependency the workspace doesn't list means the binary was built in a workspace and runs outside it, which is unknown code. A vendored module takes its sum from the main modules' `go.sum`, and `go.work.sum` isn't read.
23. **A manifest is a built layer's when it has an `the arguments of` input.** That tells an undeclared layer from a named one with no change to stored manifests.
24. **`virga env snapshot create` follows the two rules of `c.Snapshot`:** it drops the older keys of its name and layer below, and it is refused on a named layer.
25. **A remedy is its own type,** `plan.Remedy`, whose `Do` says whether it fixed something. A restart that was asked counts, whether or not its answer came back.
26. **Any failed lookup of a name counts as no answer,** a resolver that timed out included.
27. **A password-protected key is asked for at a terminal.** Virga couldn't use such a remote at all. `cli.Config.Password` prompts, and an external command then gets the decrypted key as a 0600 copy. Without a terminal, a detached run for one, the remote is refused as today.
28. **The media test attaches the raw image as a read-only disk through the API.** The substrate reaches the host through the Incus API alone, so the image is imported as an ISO volume and attached with `io.bus=nvme`, which makes it a read-only disk and not a CD-ROM. Upstream's tests install from a read-only raw image with a seed. Task 28 says what to do if Incus or IncusOS refuses.

Left for later, each with a home that Task 29 writes into SPEC.md:

- A real bootstrap run end to end. Nothing in the roadmap forms a cluster of real machines, so it stays in section 11.2 with step 6, `ForTopology` and the re-homing named as proven on fakes only.
- The nodes' certificates before a real cluster is formed, decision 11. Section 12.
- A module's part in the seeds, which `media` needs once linstor adds `incus-linstor`. Phase 9's Delivers.
- An environment named `local`, which `virga env create` accepts and an external command then refuses. Phase 8's fixes.

## Review Focus

- **A Virga checkout cloned as `virga`, or any directory of that name without an adapter.** The launcher passes it over and runs its own setup, it doesn't try to build it. Task 25's `TestFindPassesOverVirgasOwnCheckout`.
- **An adapter that doesn't compile.** The launcher prints the go tool's errors and exits 1. It never runs the build from before the edit. Task 25's `TestBuildFailsWithGosErrors`.
- **A resume of a real bootstrap killed after the cluster formed and before its remote was added.** It goes on under the record's name and isn't refused as another cluster. Task 22's `TestResumeOfABootstrapThatFormedItsCluster`.
- **Bootstrap's `--cluster` names a remote the client has, for another cluster.** The remote is left as it is and the step fails at once, it isn't rewritten. Task 23's `TestAddTheRemoteLeavesAnotherClustersRemote`.
- **`virga incusos media` onto a file that exists, or for a node with no `hardware.install`.** Refused with exit code 2 and the file untouched. Task 24's `TestMediaRefuses`.

---

### Task 1: The darwin cross-build, the holder and the probe's signals

**Files:**
- Create: `test/lint/cross-build.sh`, `runtime/holder_linux.go`, `runtime/holder_darwin.go`, `harness/probe/stop_linux.go`, `harness/probe/stop_other.go`
- Modify: `runtime/holder.go`, `harness/probe/main.go:57`, `go.mod`
- Test: `runtime/record_test.go`

**Interfaces:**
- Produces: `holderOf(pid int) (Holder, error)` per OS, unchanged for callers. `var stops []os.Signal` in `harness/probe`.

- [ ] **Step 1: Write `test/lint/cross-build.sh`,** in the form of the scripts beside it:

```sh
#!/bin/sh -eu
echo "Checking the darwin build..."

GOOS=darwin GOARCH=amd64 go build ./...
GOOS=darwin GOARCH=arm64 go vet -tags system ./...
```

- [ ] **Step 2: Run it to see it fail**

Run: `test/lint/cross-build.sh`
Expected: `harness/probe/main.go:57:30: undefined: syscall.SIGPWR`

- [ ] **Step 3: Split the probe's signals.** `stop_linux.go` has `var stops = []os.Signal{syscall.SIGPWR, syscall.SIGTERM, syscall.SIGINT}`, `stop_other.go` behind `//go:build !linux` the same without `SIGPWR`, and `main.go` calls `signal.Notify(stop, stops...)`.

- [ ] **Step 4: Split the holder.** `holder.go` keeps `Holder` and `holding`, with the comments on `Boot` and `Start` saying "the host's boot" and "the process's start time" without `/proc`. `holder_linux.go` gets today's `holderOf` and `startTime`. `holder_darwin.go` has `holderOf` with `Boot` from `unix.Sysctl("kern.bootsessionuuid")` and `Start` from `unix.SysctlKinfoProc("kern.proc.pid", pid)`, `Proc.P_starttime` in microseconds. A pid the host doesn't have is an error on both. Move `golang.org/x/sys` to the direct requirements with `go mod tidy`.

- [ ] **Step 5: Add `TestHolderOfIsStable`** to `runtime/record_test.go`:

```go
a, err := runtime.HolderOf(os.Getpid())
b, _ := runtime.HolderOf(os.Getpid())
// err is nil, a == b, a.Boot != "" and a.Start != 0
```

- [ ] **Step 6: Run the lint and the tests**

Run: `test/lint/cross-build.sh && go test ./runtime/ ./harness/... | grep -E '^(FAIL|ok|---)'`
Expected: `Checking the darwin build...`, then `ok` for each package.

- [ ] **Step 7: Commit**

```bash
git add go.mod go.sum && git commit -m "go.mod: Require golang.org/x/sys directly"
git add runtime harness/probe && git commit -m "runtime: Name an operation's holder on macOS"
git add test/lint/cross-build.sh && git commit -m "tools: Cross-build for darwin in just check"
```

Commit `go.mod` together with `runtime` if `just check` fails on a requirement nothing imports.

### Task 2: A resume refuses a record whose model lacks one of the binary's modules

**Files:**
- Modify: `runtime/operate.go:145-170` (`loadRecord`), `cli/records.go:308` (the resume help's exit code 2 line)
- Test: `runtime/operate_test.go:956` (`TestResumeRefuses`), `runtime/record_test.go:25` (`writeRecord`)

- [ ] **Step 1: Add the case to `TestResumeRefuses`**

```go
{name: "a model without one of the binary's modules",
	model: `{"core":{"nodes":{},"members":{}}}`,
	want:  []string{"world", "resume it with the virga that made the record", "virga operation abandon"}},
```

`writeRecord` writes that bare model today and `record_test.go:279,286` resume it with `worldModule`, so give its model `"world":{}`.

- [ ] **Step 2: Run to see the new case fail**

Run: `go test ./runtime/ -run TestResumeRefuses 2>&1 | grep -E '^(FAIL|ok|---|\s+operate_test)'`
Expected: FAIL in the new case, a panic in `Part` or no error.

- [ ] **Step 3: Refuse in `loadRecord`,** after `Model` returns: for each of `o.r.modules` whose `recorded.HasPart(m.Name())` is false, return `refused("operation <id>: its recorded model has no part of module <name>, which this binary has. Resume it with the virga that made the record, or give it up with virga operation abandon <id>")`. The resume help's exit code 2 line gains "or whose recorded model lacks one of this binary's modules".

- [ ] **Step 4: Run the package's tests**

Run: `go test ./runtime/ ./cli/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` twice.

- [ ] **Step 5: Commit**

```bash
git add runtime cli && git commit -m "runtime: Refuse a resume whose recorded model lacks a module"
```

### Task 3: A cluster whose names stop resolving is observed from the earlier model

**Files:**
- Modify: `module/observe.go:188` (`readCandidate`)
- Test: `module/observe_test.go` beside `TestObserveARealClusterThatWentDown` (`:536`)

- [ ] **Step 1: Write `TestObserveARealClusterWhoseNamesStopResolving`.** Observe `realTarget(t, formed(t, 3)...)` once and set `target.Earlier`. Then set `target.Wrap` to a `roundTripFunc` that fails every request with `&net.DNSError{Err: "no such host", Name: "node-1.home", IsNotFound: true}` and observe again:

```go
// err is nil, target.Dark(c), c.Server == nil, len(c.Nodes) == 3
// target.Identity(c) == earlier.Server.Fingerprint
```

A second subtest with `target.Earlier = nil` gets an error.

- [ ] **Step 2: Run to see it fail**

Run: `go test ./module/ -run TestObserveARealClusterWhoseNamesStopResolving 2>&1 | grep -E '^(FAIL|ok|---|\s+observe_test)'`
Expected: FAIL, `the remote ... answers at none of its addresses`.

- [ ] **Step 3: Count a failed lookup as no answer.** Add `func unresolved(err error) bool`, true when the chain holds a `*net.DNSError`, and `|| unresolved(err)` to the condition at `:188`.

- [ ] **Step 4: Run the package's tests**

Run: `go test ./module/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add module && git commit -m "module: Count a name that doesn't resolve as no answer"
```

### Task 4: A remedy says whether it fixed something

**Files:**
- Modify: `plan/plan.go:253-262` (`Wait`), `runtime/wait.go:46` (`held`) and `:159` (`remedy`), `cluster/poweron.go:193` (`membersOnline`) and `:241` (`restartStep`)
- Test: `plan/plan_test.go:101`, `runtime/wait_test.go:225-257`, `cluster/poweron_test.go:269`

**Interfaces:**
- Produces: `type plan.Remedy struct { Name, Say string; Do func(ctx context.Context, a *plan.Action) (fixed bool, err error) }`, and `Wait.Remedy *Remedy`.

- [ ] **Step 1: Write the tests.** In `runtime/wait_test.go` the helper becomes `remedy(runs *int, fixed bool, err error) *plan.Remedy`, the existing tests pass `true`, and `TestWaitWhoseRemedyFindsNothing` is new:

```go
runs := 0
w := plan.Wait{Name: "w", Check: never, Deadline: 400 * time.Millisecond, Stall: 50 * time.Millisecond, Remedy: remedy(&runs, false, nil)}
// held's error is runtime.ErrTimeout, never ErrStalled, and runs >= 2
```

In `cluster/poweron_test.go`, `TestRestartWhereTheLeaderIsLost` asserts `fixed == true` beside its POST, and `TestRestartFindsNoLeaderLost` has journals without `Failed to get leader cluster member address` and one node stopped: `fixed == false`, `err == nil`, `len(posts(node)) == 0` for every node.

- [ ] **Step 2: Run to see them fail to compile**

Run: `go test ./plan/ ./runtime/ ./cluster/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures that name `plan.Remedy`.

- [ ] **Step 3: Add `plan.Remedy`** and validate it where `Wait` validates its step today: a remedy needs a name, a `Do` and a `Stall`.

- [ ] **Step 4: Change the wait.** `(r *Run) remedy` returns `(fixed bool, err error)`. In `held`, a remedy that fixed something sets `remedied` and `since` as today. One that didn't sets only `since = time.Now()`, so it runs again after the next stall period and the wait can only end on its deadline. A `plan.Final` error fails the wait at once, as now.

- [ ] **Step 5: Rename `restartStep` to `restartRemedy`,** returning `*plan.Remedy`. `fixed` is true once a `RestartIncus` was asked, whether or not it returned an error, and the joined errors are the error.

- [ ] **Step 6: Run the tests**

Run: `go test ./plan/ ./runtime/ ./cluster/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` three times.

- [ ] **Step 7: Commit**

```bash
git add plan runtime && git commit -m "runtime: Let a remedy that found nothing leave its wait running"
git add cluster && git commit -m "cluster: Say whether the power-on's remedy restarted an Incus"
```

`cluster` doesn't build between the two, so squash them into the first if the commit hook builds everything.

### Task 5: SIGHUP when it isn't ignored, and the shell's signals

**Files:**
- Create: `cli/signals.go`
- Modify: `virga.go:30`, `cli/shell.go:27-51,78-143`, `cli/cli_test.go:39`, `cli/export_test.go`, `cli/operation_test.go:89` (`planMark`)
- Test: `cli/shell_test.go`, `cli/operation_test.go`

**Interfaces:**
- Produces: `func cli.Interrupts() []os.Signal`: `os.Interrupt`, `syscall.SIGTERM`, and `syscall.SIGHUP` unless `signal.Ignored(syscall.SIGHUP)`.
- Produces, in `cli`: `func holdSignals() (signals <-chan os.Signal, release func())`, which takes `Interrupts()` and `SIGQUIT`. `func (a *app) shellOn(cmd *cobra.Command, name string, t *module.Target, c *model.Cluster, command []string) error`, the half of `envShell` from the client configuration on. `var removeConfig = os.RemoveAll`.

- [ ] **Step 1: Write the shell's tests** in `cli/shell_test.go`, on a `fake.NewNode` target as `runtime/client_test.go:36` builds one, through `cli.ShellOn` in `export_test.go`. Both run in the test binary started again, as `TestMain` does for a detached run, since an unheld signal would kill the test.

`TestShellInterruptedWhileItsConfigurationIsWritten`: the fake's `/1.0` handler sends the process SIGINT. The command `touch <marker>` never ran, `TMPDIR` holds no `virga-incus-*`, and the exit code is 2.

`TestShellHoldsItsSignalsUntilTheConfigurationIsGone`: `cli.SetRemoveConfig` wraps the removal to send the process SIGINT twice and SIGHUP once before it removes. The process exits with the child's code and `TMPDIR` holds no `virga-incus-*`.

`TestShellHelpSaysContinueRunsOutside`: `virga(t, "env", "shell", "--help")` contains `virga env continue` and `outside`.

- [ ] **Step 2: Write `TestARunWithSIGHUPIgnoredGoesOn`** in `cli/operation_test.go`. Give `planMark` a key `slow`, whose step sleeps a second. Start the test binary as Virga through `sh -c 'trap "" HUP; exec "$@"'` on that operation, send it SIGHUP once its record exists, and find exit code 0 and the record done. The same run without the trap ends with exit code 1 and the record unfinished.

- [ ] **Step 3: Run to see them fail**

Run: `go test ./cli/ -run 'TestShell|TestARunWithSIGHUP' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, first on `cli.ShellOn` undefined.

- [ ] **Step 4: Implement.** `virga.Run` and the test main use `signal.NotifyContext(ctx, cli.Interrupts()...)`. `envShell` calls `holdSignals` before `runtime.ClientConfig` and defers `release` before it defers the removal, so the signals are let go only after the configuration is gone. After `ClientConfig` returns, a cancelled context or a signal already taken returns `refusal{errors.New("interrupted before the shell started")}`. `runChild` takes the channel, `runChild(cmd *cobra.Command, argv, environ []string, signals <-chan os.Signal) error`, and relays only `SIGTERM` and `SIGHUP` from it. The shell's `Long` gains: "Run virga env continue outside this shell. A virga started inside finds no virga remote, since the configuration has only the environment's."

- [ ] **Step 5: Run the tests**

Run: `go test ./cli/ . | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 6: Commit**

```bash
git add cli virga.go && git commit -m "cli: Leave SIGHUP ignored and hold the shell's signals while its configuration lives"
```

### Task 6: `virga operation wait` says where a detached process printed

**Files:**
- Modify: `runtime/run.go:111`, `cli/records.go:242-255` (`wait`), `cli/detach.go`, `cli/operation_test.go` (`planMark`)
- Test: `cli/records_test.go` beside `TestOperationWait` (`:212`)

**Interfaces:**
- Produces: `func runtime.RunDir(stateDir, id string) string`, which `Start` uses too. In `cli`, `func detachedOutput(stateDir string, rec runtime.Record) string`: the `detached.stderr` of the newest of `rec.Runs` whose directory has one, `""` when none has.

- [ ] **Step 1: Write `TestWaitSaysWhereADeadDetachedProcessPrinted`.** `planMark` gets a key `dies`, whose step calls `os.Exit(7)` when `cli.Detached()`. Run it with `--detach`, call `cli.WaitForChildren()`, then `withOps(t, o, nil, "operation", "wait", id)`:

```go
// code == 1
// stderr contains "its process is gone"
// stderr contains filepath.Join(state, "virga", "runs", id, "detached.stderr")
```

- [ ] **Step 2: Run to see it fail**

Run: `go test ./cli/ -run TestWaitSaysWhere 2>&1 | grep -E '^(FAIL|ok|---|\s+records_test)'`
Expected: FAIL, the path is missing.

- [ ] **Step 3: Implement** `RunDir` and `detachedOutput`, and append `Its output is in <path>.` to the message at `:255` when the record has no failure of its own and the path isn't empty.

- [ ] **Step 4: Run the tests**

Run: `go test ./cli/ ./runtime/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` twice.

- [ ] **Step 5: Commit**

```bash
git add runtime cli && git commit -m "cli: Name a dead detached process's output in operation wait"
```

### Task 7: The client configuration refuses `local` and gives a key that works

**Files:**
- Modify: `runtime/client.go:29-32`, `runtime/carry.go:91,170`, `runtime/target.go:43-90` (`ForRemote`), `cli/cli.go:25` (`Config`) and `:295` (`startRemote`), `virga.go`
- Test: `runtime/client_test.go:97,175`, `runtime/carry_test.go:172`, `runtime/target_test.go:196`

**Interfaces:**
- Produces: `cli.Config.Password func(file string) (string, error)`, nil when stdin isn't a terminal, which `startRemote` assigns to `conf.PromptPassword`. In `runtime`, `func holdsKey(file, key string) bool`.

- [ ] **Step 1: Write the tests.**

`TestClientConfigRefusesALocalName` also asserts `errors.Is(err, runtime.ErrRefused)`.

`TestCommandOnATargetNamedLocalIsRefused` in `carry_test.go`: `served(t)` with `target.Name = "local"` and a `carryScript` that touches a marker. The error is `runtime.ErrRefused`, the marker is absent and `TMPDIR` holds no `virga-incus-*`.

`TestClientConfigOfAPasswordProtectedKey` in `client_test.go`: write `client.key` encrypted with `x509.EncryptPEMBlock` and the password `secret`, set `conf.PromptPassword = func(string) (string, error) { return "secret", nil }`, and call `ForRemote`:

```go
// target.ClientKeyFile == ""
// after ClientConfig: client.key is a regular file, mode 0600, and
// loadClientConfig(t, dir).GetClientCertificate(remote) succeeds with no PromptPassword
```

- [ ] **Step 2: Run to see them fail**

Run: `go test ./runtime/ -run 'TestClientConfig|TestCommandOnATarget' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL in the three.

- [ ] **Step 3: Implement.** `ClientConfig` returns `refused(...)` for a name the client keeps for itself. `carry` returns an `ErrRefused` from `ClientConfig` unchanged, with a `refused` event, before `ended`. `ForRemote` keeps `ClientKeyFile` only when `holdsKey(file, key)`, the file's bytes being the key as read. `virga.Run` sets `Config.Password` beside `Confirm`, with `term.ReadPassword` and the prompt `password of <file>: ` on stderr.

- [ ] **Step 4: Run the tests**

Run: `go test ./runtime/ ./cli/ . | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add runtime && git commit -m "runtime: Refuse a target named local and copy a key its file doesn't hold"
git add cli virga.go && git commit -m "cli: Ask for a client key's password at a terminal"
```

### Task 8: Two first creates don't race on the pool

**Files:**
- Modify: `substrate/host.go:120-160` (`EnsurePool`, `createPool`)
- Test: `substrate/host_test.go`

- [ ] **Step 1: Write `TestEnsurePoolOfTwoFirstCreates`,** in the package, on a `fake.NewNode` behind a `virga` remote written to a temporary `INCUS_CONF`. If `internal/fake` imports `substrate`, serve the three paths from an `httptest` TLS server in the test instead. `POST /1.0/storage-pools` answers the first call 200 and every later one 409 `The storage pool already exists`. `GET /1.0/storage-pools/virga` answers 404 until the first POST, then the pool with status `Pending` twice, then `Created`.

```go
// two goroutines call h.EnsurePool("")
// both errors are nil, both names are "virga", exactly one created is true
```

- [ ] **Step 2: Run to see it fail**

Run: `go test ./substrate/ -run TestEnsurePoolOfTwoFirstCreates 2>&1 | grep -E '^(FAIL|ok|---|\s+host_test)'`
Expected: FAIL, `creating storage pool virga`.

- [ ] **Step 3: Read again after a failed create.** On any error of the create, `EnsurePool` reads the pool. One that is there is another create's: poll it every second, for a minute at most, until its status is `api.StoragePoolStatusCreated`, and return `created == false`. One that isn't there returns the create's error. A package variable holds the poll's interval so the test can shorten it.

- [ ] **Step 4: Run the tests**

Run: `go test ./substrate/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add substrate && git commit -m "substrate: Take a pool another create made first"
```

### Task 9: The pools are read within their own time

**Files:**
- Modify: `cluster/module.go:287-483` (`observeLists`, `readLists`, `readPools`, `reason`), `cluster/state.go` (`State`), `cluster/poweron.go:209` (`everyMemberAnswers`), `cluster/checks.go:26,60` (`Healthy`, `PoolsCreatedOn`)
- Test: `cluster/module_test.go` beside `TestReadPoolsAndDrivers` (`:427`)

**Interfaces:**
- Produces: `State.PoolsUnread string` with the tag `json:"pools_unread,omitempty"`. `func observePools(ctx context.Context, t *module.Target, c *model.Cluster) (pools map[string]map[string]Pool, drivers map[string]Driver, unread string)`.

- [ ] **Step 1: Write `TestPoolsAreReadWhenTheInstanceListIsSlow`.** With `shorten(t, 100*time.Millisecond, 200*time.Millisecond)` and `threeMembers(t)` whose `/1.0/instances` handler sleeps 500 ms:

```go
s := cluster.From(observe(t, target))
// s.Unread names the instances, s.PoolsUnread == ""
// every pool of listPools is read on every member
// waitOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "every member is online and answers for its pools").Check(c) no longer fails on the pools
```

- [ ] **Step 2: Run to see it fail**

Run: `go test ./cluster/ -run TestPoolsAreReadWhenTheInstanceListIsSlow 2>&1 | grep -E '^(FAIL|ok|---|\s+module_test)'`
Expected: FAIL, the pools are empty.

- [ ] **Step 3: Read the pools first.** `observePools` has its own `context.WithTimeout(ctx, module.RequestTimeout)` and its own `t.Cluster` connection, and does `GetServer`, `GetStoragePools` and `readPools`. `observeLists` runs after it with a fresh timeout and takes the drivers. A failure of the lists sets `Unread` and leaves the pools. `everyMemberAnswers` and `PoolsCreatedOn` read `PoolsUnread` for the pools, and `Healthy` fails on either. `reason` takes the read's name, so its text says which read ran out of time.

- [ ] **Step 4: Run the tests**

Run: `go test ./cluster/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`. The recorded models have no `pools_unread` and still load.

- [ ] **Step 5: Commit**

```bash
git add cluster && git commit -m "cluster: Read the pools within their own time"
```

### Task 10: An app deleted under its stop or its start

**Files:**
- Modify: `cluster/apps.go`, `cluster/poweroff.go:313` (`stopApp`), `cluster/poweron.go:397` (`startApp`)
- Test: `cluster/poweroff_test.go:337`, `cluster/poweron_test.go:407`

**Interfaces:**
- Produces: `func gone(srv incus.InstanceServer, name string) bool` in `apps.go`, a `GetInstance` whose error is a 404. `startApp(ctx context.Context, a *plan.Action, srv incus.InstanceServer, e StoppedApp) error`.

- [ ] **Step 1: Write the tests,** each with two cases, the state change answered 404 and its operation failed with `node.FailedOperation(path, "Instance not found")`.

`TestStopPassesOverAnAppDeletedUnderIt`: the first GET of `a` answers Running and every later one 404. `Do` returns nil, `len(stopsOf(t, node))` is 1 in the first case, and the action said `passed over a, Incus no longer has it`.

`TestStartLeavesAnAppDeletedUnderIt`: with `cluster.ShortenStart(t, 2*time.Second, 50*time.Millisecond)`, the GET of `a` answers Stopped once, for the pick, then 404. `Do` returns nil within a second, `len(startsOf(node, "a"))` is 1 and the action said `left alone: a, it is gone`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./cluster/ -run 'TestStopPassesOverAnAppDeleted|TestStartLeavesAnAppDeleted' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL in both.

- [ ] **Step 3: Implement.** `stopApp` checks `gone` after a failed `changeState`, the clean one or the forced one, says the line and returns nil. `startApp` checks it after a failed start whose `runs` is false. The read is needed because a failed operation's error carries no status.

- [ ] **Step 4: Run the tests**

Run: `go test ./cluster/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add cluster && git commit -m "cluster: Pass over an app deleted under its stop or its start"
```

### Task 11: The evacuation's notes are exact

**Files:**
- Modify: `cluster/reboot.go:35` (`evacuationNotes`), `cluster/devices.go:15-80`, `cluster/module.go:303-420` (`readLists`, `readVolumes`)
- Test: `cluster/reboot_test.go:66`, `cluster/devices_test.go:10`

**Interfaces:**
- Produces: `type volumeRef struct{ pool, project, member, name string }`. `fixedBy(i api.Instance, drivers map[string]Driver, custom map[volumeRef]api.StorageVolume, volumeProjects map[string]string) []string`, and the same last parameter on `canMigrate` and `diskMoves`. `customVolumeOf(custom map[volumeRef]api.StorageVolume, pool, project, member, source string) (api.StorageVolume, bool)`, one lookup.

- [ ] **Step 1: Write the tests.**

New `TestFixedBy` cases: `a volume of the same name on another member` (the instance's member has none, so the device doesn't keep it), and `a project with its own volumes whose volume is only in default` (`volumeProjects["apps"] == "apps"`, the volume is in `default`, so it isn't found and the device counts as fixed, as Incus would fail to find it).

`TestEvacuationNotesSayTheVolumesWerentListed`: `VolumesUnread = "pool local: boom"` adds the note `the pools' volumes weren't all listed, so which instances a device keeps on node-2 and which are copied isn't known: pool local: boom`.

`TestEvacuationNotesLeaveAStoppedInstance`: `inStatus(on("gone", "node-2", "data"), "Stopped")` is in the line `default/gone is stopped already and stays so, the restore starts only what ran` and in neither list that ends `the restore starts them`. `TestEvacuationNotes` expects the same of its `default/gone`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./cluster/ -run 'TestFixedBy|TestEvacuationNotes' 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: build failures on the new parameter, then FAIL.

- [ ] **Step 3: Implement.** `readLists` adds `srv.GetProjects()` and builds `volumeProjects`: a project maps to itself when `features.storage.volumes` is true and to `api.ProjectDefaultName` otherwise, Incus's `StorageVolumeProject`. A failed read sets `Unread`. `readVolumes` fills `member` from the volume's `Location`. `evacuationNotes` adds the unread note and the stopped line.

- [ ] **Step 4: Run the tests**

Run: `go test ./cluster/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add cluster && git commit -m "cluster: Make the evacuation's notes exact"
```

### Task 12: The pool step keeps what it doesn't know, and the wipe gets its time

**Files:**
- Modify: `incusos/storage.go:116-240` (`wipeStep`, `poolStep`, `readStorage`, `memberPool`), `incusos/client.go:41`, `incusos/export_test.go`
- Test: `incusos/storage_test.go:226,326`

**Interfaces:**
- Produces: `type storageRead struct { Config json.RawMessage; State osapi.SystemStorageState }`, what `readStorage` returns in place of `osapi.SystemStorage`. `func withPools(config json.RawMessage, pools []osapi.SystemStoragePool) (json.RawMessage, error)`. `func (c *Client) Within(d time.Duration) *Client`, a copy whose requests get `d` and that stays on the route the client last used. `var wipeTimeout = 5 * time.Minute`, and `ShortenWipe(t, d)` in `export_test.go`.

- [ ] **Step 1: Write the tests.**

`TestCreatePoolKeepsWhatItDoesNotKnow`: the GET answers a `map[string]any` config with `"future_field": {"a": 1}`, `"scrub_schedule": "0 4 * * 0"` and `"device_rules": [{"id": "x"}]`. Decode the PUT's `config` into `map[string]json.RawMessage`:

```go
// put["future_field"] is byte-equal to what the GET gave
// put["scrub_schedule"] and put["device_rules"] are kept
// put["pools"] decodes to the one new pool
```

`TestWipeOutlastsTheRequestTimeout`: with `shorten(t, 200*time.Millisecond, 200*time.Millisecond)` the wipe's handler sleeps 500 ms and `Do` returns nil. With `ShortenWipe(t, 100*time.Millisecond)` too, `Do` returns an error and `plan.IsFinal(err)` is false.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./incusos/ -run 'TestCreatePoolKeeps|TestWipeOutlasts' 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: FAIL, `future_field` is missing and the wipe times out.

- [ ] **Step 3: Implement.** `withPools` goes through a `map[string]json.RawMessage` and replaces `"pools"` alone. The PUT's body is `struct{ Config json.RawMessage `json:"config"` }`. `readNode`'s typed read of the storage stays. The wipe sends through `client.Within(wipeTimeout)`.

- [ ] **Step 4: Run the tests**

Run: `go test ./incusos/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add incusos && git commit -m "incusos: Keep a storage config's unknown fields and give the wipe five minutes"
```

### Task 13: The reboot's gate, the evacuation's wait and the boot's id

**Files:**
- Modify: `incusos/reboot.go:57-260` (`planReboot`, `evacuateStep`, `rebooted`), `incusos/member.go:18-40` (`memberState`), `incusos/module.go:412-430` (`readNode`), `incusos/state.go:50` (`Node`), `incusos/client.go`
- Test: `incusos/reboot_test.go:143,169,243`, `incusos/module_test.go:268`

**Interfaces:**
- Produces: `Node.BootID string` with the tag `json:"boot_id,omitempty"`. `func (c *Client) BootID(ctx context.Context) (string, error)`, the `_BOOT_ID` of `GET /1.0/debug/log?boot=0&entries=1`. `func ownStatus(p *plan.Plan, member string) model.Check`, the gate `<member> is online or evacuated`.

- [ ] **Step 1: Write the tests.**

`TestRebootGates` gains: `withStatus(recorded(t, "clustered.json"), "node-2", model.Offline)` fails the gate `node-2 is online or evacuated` with `node-2 is Offline`, and it passes with `rebootPlan(c, "node-2", "reboot node-2")`, whose reboot began. `TestRebootPlan`'s gate list gains the name.

`TestEvacuationOutlastsTheDeadline`: `ShortenReboot(t, 200*time.Millisecond)`, and the handler of `/1.0/operations/state/wait` answers a Running `api.Operation` until 700 ms have passed, then Success. The evacuate step's `Do` returns nil and the action said `the evacuation of node-2 still runs`. The restore's case in `TestRebootSteps` that wanted a non-final error after the deadline now wants nil.

`TestEvacuateWaitsForAnEvacuationUnderWay`: the member's `GET /1.0/cluster/members/node-2` answers `Evacuating` twice and then `Evacuated`. `Do` returns nil with no POST to `/1.0/cluster/members/node-2/state`.

`TestRebootedWithAClockThatSteps`: the planned model's node-2 has `BootID: "aaaa"`. A live node-2 with `Booted` an hour later and the same id leaves the reboot step's `Done` failing. With `BootID: "bbbb"` and a `Booted` an hour earlier, `Done` holds. A row with either id empty decides as `TestRebooted` does today.

`TestObserveBooted` asserts the `BootID` the fake's journal entry gave, and `""` with the journal answering 500 and the rest of the node read.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./incusos/ -run 'TestReboot|TestEvacuat|TestObserveBooted' 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: build failures on `BootID`, then FAIL.

- [ ] **Step 3: Implement the gate** in `planReboot`, after `<m> is a member and answers`. It passes on `model.Online`, on `model.Evacuated` and once `p.Began(rebootName(member))`, and otherwise fails with `<member> is <status>: <message>`.

- [ ] **Step 4: Implement the wait.** `memberState` bounds only its asking, the retries while Incus answers 503, by `rebootDeadline`. Then it waits in slices of `rebootDeadline`: while the operation's status is Running and the run's context lives, it says `the <action> of <member> still runs` and waits again. Before it asks for an evacuation it reads the member, and one that is `Evacuating` is polled every `memberRetry` until it no longer is, with the line `<member> is evacuating already, waiting for it`, and nothing is asked.

- [ ] **Step 5: Implement the id.** `readNode` reads it beside its other reads, and a failed read leaves it empty. `rebooted` compares ids when both models have one, and otherwise decides as now.

- [ ] **Step 6: Run the tests**

Run: `go test ./incusos/ ./cluster/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` twice.

- [ ] **Step 7: Commit**

```bash
git add incusos && git commit -m "incusos: Gate a reboot on its member's status, wait out the evacuation and tell a boot by its id"
```

### Task 14: A check that ends on another status, and a resume after one that staged nothing

**Files:**
- Modify: `incusos/update.go:21-28,300-390` (`checkStep`, `hasStaged`, `checkFinished`, `checkFailed`, `finished`), `incusos/module.go:425`, `incusos/state.go:62` (`Updates`)
- Test: `incusos/update_test.go:569,621,635`, `incusos/module_test.go`

**Interfaces:**
- Produces: `Updates.InProgress *bool` (`json:"in_progress,omitempty"`) and `Updates.OSStatus string` (`json:"os_status,omitempty"`). `func underWay(status string) bool`. `func ended(n Node, since time.Time) bool`.

- [ ] **Step 1: Write the tests.**

`TestStageWaitOnEachStatus`, a table over `lastChecked(c, "node-1", later, status)` and the wait `node-1 staged B`:

| Status | The wait |
|---|---|
| `Checking for Secure Boot updates`, `Secure Boot update check completed`, `Checking for application updates`, `Application update check completed`, `Checking for OS updates` | goes on |
| `Failed to check for update for application 'incus'`, `Failed to reload application incus` | goes on |
| `OS update check completed`, with nothing staged | gives up, `finished its check and staged` |
| `Failed to check for OS updates`, `Failed to clear provider cache` | gives up |
| `unable to reach provider: boom`, an error's own text | gives up, `node-1's check ended on: unable to reach provider: boom` |

`TestStageWaitOnANodeThatReportsInProgress`: with `InProgress` false and `last_check` moved, the status `Checking for OS updates` gives up. With it true, `OS update check completed` goes on.

`TestStageWaitWhenGPUSupportIsNotOffered`: `InProgress` false, the status `Failed to check for update for application 'gpu-support'`. The wait gives up with `model.ErrWontRecover` and names the status. The same status with `InProgress` nil goes on.

`TestCheckStepDone` gains: a check since the plan that ended on `OS update check completed` with A staged and B wanted isn't done. `TestResumeChecksAgainAfterACheckThatStagedNothing`: `updatePlan(planned, UpdateArgs{}, []string{"check node-1"})` against such a live model has `check node-1` in `toDo(p, live)`.

`TestPartRoundTrips` covers the two fields, and a node test reads `in_progress` and `os_status` from a fake's `/1.0/system/update`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./incusos/ -run 'TestStageWait|TestCheckStepDone|TestResumeChecksAgain' 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: build failures on `InProgress`, then FAIL.

- [ ] **Step 3: Implement.** `readNode` decodes the update's state into its own struct: the vendored state embedded, with `InProgress *bool `json:"in_progress"`` and `OSStatus string `json:"os_status"``. `underWay` holds for the five statuses of the table's first row and for the per-application failures `checkFailed` passes over today. `ended` is `last_check` after `since` and, where `InProgress` isn't nil, not `*InProgress`, else not `underWay`. `hasStaged` and `checkFinished` give up with `<member>'s check ended on: <status>` on a check that ended and neither finished nor staged the target. `checkStep`'s `Done` fails, before its last `return nil`, on a check since the plan that ended without staging the release.

A resume's check that again stages nothing leaves `Done` failing, so the step fails after its minute with that reason. That is right, and no deadline changes for it.

- [ ] **Step 4: Run the tests**

Run: `go test ./incusos/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add incusos && git commit -m "incusos: End a stage on a check that ended, whatever its status"
```

### Task 15: The index's signature

**Files:**
- Create: `release/root-E1.crt`, `release/verify.go`, `release/verify_test.go`
- Modify: `release/index.go`, `internal/fake/index.go`, `go.mod`

**Interfaces:**
- Produces: `func release.Root() *x509.Certificate`, upstream's root, embedded. `func release.ParseVerifiedIndex(sjson []byte, root *x509.Certificate) (*Index, error)` and `func release.ReadVerifiedIndex(ctx context.Context, client *http.Client, serverURL string, root *x509.Certificate) (*Index, error)`. `var release.ErrSignature`. In `internal/fake`, `func SignedIndexBy(t testing.TB, idx images.Index) (sjson []byte, root *x509.Certificate)`.

- [ ] **Step 1: Take the root.** Copy the PEM of `const defaultRootCA` in `internal/security/signature/rootca.go` of `github.com/FuturFusion/operations-center` at `c4a46001` into `release/root-E1.crt`, and check it:

Run: `openssl x509 -in release/root-E1.crt -noout -subject -fingerprint -sha256`
Expected: `CN=Incus OS - Root E1, O=Linux Containers` and the fingerprint of the Global Constraints. If either differs, stop and say so.

- [ ] **Step 2: Write `SignedIndexBy`,** which makes a root and a leaf it signs, and writes the index as S/MIME in the layout `SignedIndex` writes and `ParseIndex` reads, signed by the leaf with `pkcs7.NewSignedData`, the leaf's certificate in it.

- [ ] **Step 3: Write `release/verify_test.go`.**

```go
// TestParseVerifiedIndex: sjson, root := fake.SignedIndexBy(t, idx)
//   ParseVerifiedIndex(sjson, root) gives the index, equal to ParseIndex(sjson)'s
// TestIndexSignedByAnother: _, other := fake.SignedIndexBy(t, idx)
//   ParseVerifiedIndex(sjson, other) fails with errors.Is(err, release.ErrSignature)
// TestIndexChangedAfterItWasSigned: one byte of the content flipped, ErrSignature
// TestIndexWithNoSignature: fake.SignedIndex(t, idx), ErrSignature
// TestRootIsUpstreams: sha256 of release.Root().Raw is the fingerprint of the Global Constraints
```

- [ ] **Step 4: Run to see them fail**

Run: `go test ./release/ -run 'TestParseVerified|TestIndex|TestRootIs' 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: build failures on `ParseVerifiedIndex`.

- [ ] **Step 5: Implement** with `github.com/smallstep/pkcs7`: parse the signed data, verify it with a pool that holds `root` alone, and read the index from the verified content, never from the unverified text. Every failure wraps `ErrSignature`. `go mod tidy` moves the module to the direct requirements.

- [ ] **Step 6: Run the tests and the license check**

Run: `go test ./release/ ./internal/... | grep -E '^(FAIL|ok|---)' && test/lint/licenses.sh`
Expected: `ok`, and the license check passes.

- [ ] **Step 7: Commit**

```bash
git add go.mod go.sum release internal/fake && git commit -m "release: Verify an index's signature against upstream's root"
```

### Task 16: The update reads its offer once per run

**Files:**
- Modify: `op/op.go` (`Spec`, `Intent`, `Operation`), `runtime/operate.go:70-88` (`Operate`), `incusos/module.go:97`, `incusos/offer.go:17-80`, `incusos/update.go:89-200` (`planUpdate`, `target`, the spec's `Description`), `incusos/export_test.go`
- Test: `op/op_test.go`, `runtime/operate_test.go`, `incusos/update_test.go:118`, `incusos/module_test.go:218`

**Interfaces:**
- Consumes: `release.ReadVerifiedIndex`, `release.Root`, `fake.SignedIndexBy` from Task 15.
- Produces: `op.Spec[A].Observe func(ctx context.Context, t *module.Target, c *model.Cluster) error`, nil for none, and `Intent.Observe(ctx context.Context, t *module.Target, c *model.Cluster) error`. In `incusos`, `func observeOffers(ctx context.Context, t *module.Target, c *model.Cluster) error`, `var upstreamProxy = http.ProxyFromEnvironment` and `var indexRoot = release.Root`, with `SetUpstreamProxy(t, url)` and `SetRoot(t, root)` in `export_test.go`.

- [ ] **Step 1: Write the runtime's test,** `TestOperateObservesForItsOperationOnce`: an operation whose `Observe` counts its calls and sets a field of the `world` part, and whose plan has a wait that polls three times.

```go
// the count is 1 after the run, and the gate saw the field set
// a resume of the same record leaves it at 2, once per run
// a dry run calls it once
```

- [ ] **Step 2: Write the module's tests.**

`TestObserveReadsNoIndex`, which replaces `TestObserveReadsTheOffer`: after `observe` of a virtual target and of a real one, `mirror.requests == 0` and `From(c).Offers` is empty.

`TestUpdateObservesTheOfferOnce`: `incusos.Update.With(UpdateArgs{}).Observe(ctx, target, c)` on a virtual target fills `Offers` from `serveIndex(t, releaseOn("B", "stable"))` with one request.

`TestOfferOfARealCluster`: the real target's nodes follow a server that serves `fake.SignedIndexBy`'s index, with `incusos.SetRoot(t, root)`. The offer has the release. With `fake.SignedIndex`, the dummy, the offer's `Unread` contains `signature` and `Target` reports the release unknown.

`TestOfferOnTheDefaultServer`: a provider `images` with no `server_url` gets an offer under `release.Upstream`.

`TestOfferProxies`: with `incusos.SetUpstreamProxy(t, proxyURL)`, a real target's read reaches the fake proxy and a virtual target's doesn't.

`TestTarget`'s two real-cluster cases become a real cluster whose offer gives its release. `TestUpdateOfAnUpToDateRealCluster`: every member runs the offered release, the plan has no step and `p.Notes()` has `every member runs B, the newest on stable, nothing to update`.

- [ ] **Step 3: Run to see them fail**

Run: `go test ./op/ ./runtime/ ./incusos/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `Observe`.

- [ ] **Step 4: Implement the hook.** `Operation.Observe` calls the spec's, nil when it has none. `Operate` calls `q.Intent.Observe(ctx, target, c)` on the run's first observation, before the gates, for a first run, a resume and a dry run alike, and for an operation a command or a person carries out. An error fails the run before a record is written. Later observations of the run don't call it.

- [ ] **Step 5: Implement the offer.** `Module.Observe` drops `readOffers`. `incusos.Update`'s spec sets `Observe: observeOffers`, which sets `From(c).Offers`. `readOffers` keys on `serverURL(n)`, so an empty `server_url` is `release.Upstream`. A virtual target reads through `direct()` with `release.ReadIndex`. A real one reads through a transport whose proxy is `upstreamProxy`, with `release.ReadVerifiedIndex` and `indexRoot()`. `target()` drops its real-cluster case, and the spec's `Description` drops "on a real cluster". `planUpdate` adds the note when no member is behind the target.

A resume plans from the recorded model, which holds the first run's offers, and its gates run on a live model that `Observe` filled again, so `offersRelease` needs no change.

- [ ] **Step 6: Run the tests**

Run: `go test ./op/ ./runtime/ ./incusos/ ./cluster/ ./cli/ ./harness/... | grep -E '^(FAIL|ok|---)'`
Expected: `ok` for each.

- [ ] **Step 7: Commit**

```bash
git add op runtime && git commit -m "runtime: Let an operation read what it needs once per run"
git add incusos && git commit -m "incusos: Read the provider's offer for the update alone, verified on a real cluster"
```

### Task 17: The roll checks each member's release

**Files:**
- Modify: `incusos/update.go:128-130` (the roll's loop)
- Test: `incusos/update_test.go:211` (`TestUpdatePlan`, `rolled`), `incusos/hooks_test.go` (`hookedRolled`)

**Interfaces:**
- Produces: `func bootedTarget(member, release string) model.Check`.

- [ ] **Step 1: Write the tests.** `rolled(member)` and `hookedRolled` end with `wait <member> runs B`. `TestRollStopsAtAMemberThatBootsAnotherRelease`, with `first` and `second` the first two members of the roll:

```go
for _, booted := range []string{"A", "C"} {
	live := rebootedOnto(planned, booted, first)
	err := waitOf(t, p, first+" runs B").Check(live)
	// errors.Is(err, model.ErrWontRecover), and err names booted and B
}
// in entryKinds(p), "wait "+first+" runs B" comes before "step evacuate "+second
```

- [ ] **Step 2: Run to see them fail**

Run: `go test ./incusos/ -run 'TestUpdatePlan|TestUpdateHooks|TestRollStops' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, the wait is missing.

- [ ] **Step 3: Add the wait** after each member's `rebootEntries`: `plan.Wait{Name: name + " runs " + release, Check: bootedTarget(name, release), Deadline: rebootDeadline}`. The check returns the read's error while the node is unread, nil on the target, and otherwise `model.WontRecover("<member> booted <running>, not <release>. IncusOS may have staged a newer release mid-roll, or the older image was picked at the boot menu")`.

- [ ] **Step 4: Run the tests**

Run: `go test ./incusos/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add incusos && git commit -m "incusos: Stop the roll at a member that boots another release"
```

### Task 18: Keying a chain runs `go list` once

**Files:**
- Modify: `layer/key.go:46-120` (`Coder`, `Wanted`, `data`), `layer/code.go:76-240` (`Hasher.Code`, `listed`, `listedPackage`), and every caller and fake of `Code`, `grep -rn '\.Code(' --include=*.go .`
- Test: `layer/key_test.go:80`, `layer/code_test.go:79`

**Interfaces:**
- Produces: `type Coder interface { Code(roots [][]string) ([][]Input, error) }`, one list of inputs per list of roots, in order. `func (h *Hasher) Code(roots [][]string) ([][]Input, error)`.

- [ ] **Step 1: Write the tests.**

`TestWantedAsksForItsCodeOnce`: `fakeCoder` gains `calls *int`. A chain of three layers leaves it at 1, and each layer's inputs are the ones `TestWantedChain` expects today.

`TestWantedRefusesDataWithoutATopology`: `layer.Wanted(l, layer.Data{Release: "x"}, modules, code)` returns an error that contains `topology`, with no panic.

`TestCodeOfSeveralRootsRunsGoListOnce`: the go tool is a script that appends its arguments to a file and execs the real one. `h.Code([][]string{{"example.test/m/a"}, {"example.test/m/b"}})` leaves one line with `-deps` in the file, the first list has `package example.test/m/a` and `package example.test/m/b`, since `a` imports `b`, and the second has no `package example.test/m/a`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./layer/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `Code`'s signature.

- [ ] **Step 3: Implement.** `Hasher.Code` runs one `go list -deps` over the union of the roots, with `Imports` added to the listed fields, and gives each list of roots the packages reachable from it, `func reachable(packages []listedPackage, roots []string) []listedPackage`, a walk over `Imports` that skips `C` and an import no package was listed for. `Wanted` gathers every layer's roots in its first loop and calls `code.Code` once, and it refuses a nil `d.Topology` first with `the layers' data has no topology`.

- [ ] **Step 4: Run the tests**

Run: `go test ./layer/ ./runtime/ ./harness/... ./cli/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` for each.

- [ ] **Step 5: Commit**

```bash
git add layer runtime harness cli && git commit -m "layer: Key a chain with one run of go list"
```

### Task 19: The hasher follows the build: workspaces, vendored modules and a go tool that hangs

**Files:**
- Modify: `layer/code.go:38-60` (`newHasher`), `:187-200` (`goList`), `:228-260` (`listedModule`, `input`), `sourceFailure`
- Test: `layer/code_test.go`

**Interfaces:**
- Produces: `var listMainsDeadline = 10 * time.Second`. `func (h *Hasher) goSums() (map[string]string, error)`, keyed `<path> <version>`. `listedModule.Dir string`.

- [ ] **Step 1: Write the tests,** each on `tree(t)` and `newHasher(dir, info, goTool(t))`.

| Test | Fixture | Asserts |
|---|---|---|
| `TestCodeInAWorkspace` | a second module `example.test/lib` beside the tree and a `go.work` that uses both, `a` importing it, `info.Deps` with `{Path: "example.test/lib", Version: "(devel)"}` | `package example.test/lib` is an input, and it changes when a file of `lib` is edited |
| `TestCodeOfABinaryBuiltOutsideItsWorkspace` | the same tree, `info.Deps` with `lib` at `v1.0.0` and a sum, `go.mod` requiring it, `go.sum` with that sum and the module vendored so no cache is needed | `module example.test/lib@v1.0.0` is an input and `package example.test/lib` isn't |
| `TestCodeOfABinaryBuiltInAWorkspaceItLeft` | no `go.work`, `info.Deps` with `lib` as `(devel)` | `ErrUnknownCode`, and the reason says `built in a go.work workspace and runs outside it` |
| `TestCodeOfAVendoredModule` | `go.mod` requires `example.test/dep v1.0.0`, `go.sum` has a made-up `h1:` for it, `vendor/example.test/dep/dep.go`, and `vendor/modules.txt` with `# example.test/dep v1.0.0`, `## explicit` and `example.test/dep` | `module example.test/dep@v1.0.0` carries `go.sum`'s hash |
| `TestCodeOfAModuleReplacedByADirectory` | `replace example.test/lib => <a second temporary module>` | `package example.test/lib` changes on an edit, and no `module example.test/lib@` input exists |
| `TestCodeFromASubdirectory` | `newHasher(filepath.Join(dir, "a"), ...)` | the same inputs as from the root |
| `TestCodeFailureNamesTheRoot` | the root `example.test/m/nope` | the error isn't `ErrUnknownCode` and contains `go list example.test/m/nope` |
| `TestHasherGivesUpOnAGoToolThatHangs` | the go tool is `#!/bin/sh` and `exec sleep 60`, `listMainsDeadline` set to 100 ms | `ErrUnknownCode` within a second, and the reason says `go list gave no answer` |

- [ ] **Step 2: Run to see them fail**

Run: `go test ./layer/ -run 'TestCode|TestHasher' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL in the workspace, vendored and hanging cases. The replaced, subdirectory and root cases may pass already, they cover paths that had no test.

- [ ] **Step 3: Implement.** `newHasher` lists the main modules with their directories, `go list -m -f '{{.Path}}\t{{.Dir}}'`, under `listMainsDeadline` with `exec.CommandContext` and a `WaitDelay`. It compares them with `info.Deps`: a listed main module that the build info has at a released version sets `GOWORK=off` for every later `go list`, and a `(devel)` dependency that isn't listed makes the code unknown with the reason of the table. `goSums` reads the `go.sum` of each main module and skips the `/go.mod` lines. A listed module with no sum takes its sum from there, its replacement's when it is replaced by a version. One that still has none fails as today. `go list -deps` stays unbounded, since a cold build cache is slow and not hung.

- [ ] **Step 4: Run the tests**

Run: `go test ./layer/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add layer && git commit -m "layer: Hash a workspace as the build saw it, and a vendored module by go.sum"
```

### Task 20: Layers that are judged, dropped and refused

**Files:**
- Modify: `layer/key.go:27,146,222` (`Manifest`, the arguments' input name, `Diff`), `runtime/layers.go:151-200` (`SnapshotLayer`, `checkNamed`), `:893` (`current`), `:974` (`changed`), `runtime/export_test.go`
- Test: `layer/key_test.go:278`, `runtime/layers_test.go:153,297`

**Interfaces:**
- Produces: `func (m Manifest) Built() bool`, true when an input's name starts with `the arguments of `. In `runtime`, `func olderKeys(stored []layer.Manifest, m layer.Manifest) []env.LayerRef` and `func checkTakenOn(known []layer.Layer, name string, on layer.Manifest) error`.

- [ ] **Step 1: Write the tests.**

`TestCurrent` gains two rows, both false: `a layer the setup no longer declares, on c1`, whose manifest has an input `the arguments of x.y`, and `a named layer on that`. `TestChangedNamesAnUndeclaredLayer`: `changed` gives `layer gone is no longer one the setup declares`.

`TestOlderKeys`: with `mine` on clustered at two keys, `other` on clustered and `mine` on installed, `olderKeys(stored, newMine)` is the old `mine` on clustered alone.

`TestCheckTakenOn`: for `layer.NamedManifest("mine", clustered, nil)` the error is `runtime.ErrRefused` and reads `layer two would be taken on layer mine, which this binary doesn't build, and a named layer starts only from one it does: installed, clustered`. For the manifests of clustered and installed it is nil.

`TestNamedManifestTakesItsCode` expects `Diff(none, coded)` to be `["it was taken with virga env snapshot create, which keys no test's code"]`, and `TestRouteToANamedLayer`'s `byHand` case finds that line in the refusal.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./layer/ ./runtime/ 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: build failures on `OlderKeys` and `CheckTakenOn`, then FAIL.

- [ ] **Step 3: Implement.** `current` returns false at the first manifest on its way down that the binary doesn't know and that is `Built()`, and `changed` names it. `SnapshotLayer` calls `checkTakenOn` once it has found the layer the environment runs from and before it stops anything, and after `take` it drops each of `olderKeys` with `drop` and the event `layer <name>: deleted, key <short key>`. `Diff` returns the one line when the stored manifest has no inputs and the wanted one has some.

- [ ] **Step 4: Run the tests**

Run: `go test ./layer/ ./runtime/ ./cli/ ./harness/... | grep -E '^(FAIL|ok|---)'`
Expected: `ok` for each.

- [ ] **Step 5: Commit**

```bash
git add layer runtime && git commit -m "runtime: Judge an undeclared layer stale, drop a named layer's older keys and refuse one on a named layer"
```

### Task 21: A topology of real hardware

**Files:**
- Modify: `topology/topology.go`, `cli/cli.go:25-145` (`Config`, `app`, `Run`), `harness/harness.go:60-90` (`Start`)
- Test: `topology/topology_test.go`, `cli/cli_test.go`

**Interfaces:**
- Produces:
  - `Node.Address string`, tagged `json:"address,omitempty" yaml:"address,omitempty"`.
  - `Hardware.Update *seed.Update`, `Hardware.Provider *seed.Provider`, `Hardware.Services *seed.Services` and `Hardware.Applications *seed.Applications`, tagged as `Install` and `Network` are, `seed` being incus-osd's `api/seed`.
  - `func (n Node) Endpoint() string`, the address with `:8443` when it names no port, `""` for a node with none.
  - `func (t *Topology) Real() bool`, true when it has nodes and every one has an address.
  - `func (t *Topology) WithoutHardware() *Topology`, a deep copy whose nodes have a zero `Hardware`.
  - `func MustParse(data []byte) *Topology`, which panics on a topology `Parse` refuses.

- [ ] **Step 1: Write the tests.**

```go
// TestEndpoint: "10.0.0.11" gives "10.0.0.11:8443", "n1.home:9443" stays, "[fd00::11]" gives "[fd00::11]:8443", "" gives ""
// TestReal: the reference isn't, three addressed nodes are
// TestValidateAddresses: node-1 addressed and node-2 not is refused with
//   "node-2 has no address and node-1 has one, a topology addresses every node or none"
//   an address with a space, or with a port that isn't a number, is refused and named
// TestWithoutHardware: a node with hardware.network loses it and keeps its address and drives,
//   the original still has it, and the reference's YAML is byte-equal before and after
// TestHardwareRoundTrips: a YAML topology with hardware.update, hardware.provider, hardware.services
//   and hardware.applications parses and writes back equal
// TestMustParse: panics on "nodes: []"
```

In `cli`, `TestTheModelHasNoHardware`: a `Config.Topology` whose node has `hardware.network` with a WireGuard key. `virga env show` on a fake environment made from it and the JSON of a recorded model contain neither the key nor the word `hardware`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./topology/ ./cli/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `Endpoint`.

- [ ] **Step 3: Implement the topology.** `Validate` checks the addresses. The schema comment of `reference.yaml` gains `address: ""  # real hardware: where its Incus answers, a host or host:port`.

- [ ] **Step 4: Hand the engine a topology without hardware.** `cli.Run` keeps the topology as given in `app.given` and replaces `Config.Topology` with `WithoutHardware()` before the command tree is built, so only Task 24's commands see `given`. `harness.Start` does the same with `s.Topology` on entry.

- [ ] **Step 5: Run the tests**

Run: `go test ./topology/ ./cli/ ./harness/... ./layer/ ./runtime/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` for each. No layer key of the reference topology changes, `TestKeyChangesWithEachInput` and the manifests in `test/` still pass.

- [ ] **Step 6: Commit**

```bash
git add topology && git commit -m "topology: Give a real node its address and the rest of its seeds"
git add cli harness && git commit -m "cli: Keep a topology's hardware out of everything but media"
```

### Task 22: A target built from a topology

**Files:**
- Modify: `runtime/target.go:43` (`ForRemote`), `module/target.go:35-75` (`Target`), `module/observe.go` (where `Nodes` are built), `op/op.go` (`Spec`, `Definition`), `runtime/operate.go:227-245` (`checkCluster`, the unfinished check), `cli/cli.go:295` (`startRemote`), `cli/operation.go`, `cli/records.go` (resume)
- Test: `runtime/target_test.go:65`, `module/observe_test.go`, `module/target_test.go`, `runtime/operate_test.go`, `cli/operation_test.go`

**Interfaces:**
- Consumes: `Topology.Real`, `Node.Endpoint` from Task 21.
- Produces:
  - `func runtime.ForTopology(conf *cliconfig.Config, name string, t *topology.Topology) (*module.Target, error)`.
  - `func runtime.ForRemote(conf *cliconfig.Config, remote string, t *topology.Topology) (*module.Target, error)`, the topology kept when it is real and dropped otherwise.
  - `func (t *module.Target) Rehome(ctx context.Context, certificate string) error`.
  - `op.Spec[A].Forms bool` and `Definition.Forms() bool`.

- [ ] **Step 1: Write the targets' tests.**

`TestForTopology`: for a client configuration with a certificate and no remote `home`, and three addressed nodes:

```go
// target.Name == "home", target.Topology == t, !target.Virtual, target.Insecure
// target.Addresses == map[string]string{"node-1": "10.0.0.11:8443", ...}
// len(target.Entries) == 0, target.ServerCertificate == ""
// target.ClientCertificate and ClientKey are the client's own
// target.Identity(unformed) == "remote:home" and target.Identity(formed) == "remote:home"
```

`TestForTopologyRefuses`, each `runtime.ErrRefused`: a topology that isn't real, which says `a topology whose nodes have addresses`, the name `local`, and a client with no certificate, which names `incus remote generate-certificate`.

`TestForRemote` gains: with a real topology the target has it and no `Addresses`, and with the reference it has none.

`TestObserveARealClusterWithATopology` in `module`: three members behind `Entries` and a topology of four addressed nodes. `c.Topology` is set, and `c.Nodes["node-4"].Address` is its endpoint.

`TestRehome`: a `FileKeeper` in a temporary directory with documents of `incusos` and `cluster` under `remote:home`. After `Rehome(ctx, certificate)` on a target whose `ID` is `remote:home`, `Load` of the certificate's fingerprint has both and `Load("remote:home")` has none. On a target with no `ID` it does nothing.

- [ ] **Step 2: Write the runtime's and the CLI's tests.**

`TestResumeOfABootstrapThatFormedItsCluster`: a record whose `Cluster` is `remote:home`, resumed on a target with `ID: "remote:home"` whose observation has a server. It isn't refused, and its steps' `Keep` and the observation's load both use `remote:home`.

`TestARunThroughTheRemoteSeesTheBootstrapUnfinished`: a target named `home` with no `ID`, formed, and an unfinished record under `remote:home`. A new operation is refused and names `virga operation resume <id>`.

In `cli`, with the test module's operation `forms` declared `Forms: true`, a temporary `INCUS_CONF` that has a certificate and no remote `home`, and a `Config.Topology` addressed at `fake` nodes:

```go
// TestFormsTakesAClusterTheClientLacks:
//   "ops forms --cluster home --dry-run" exits 0 and its header has "home" and "not formed yet, 3 nodes"
//   "ops mark --cluster home --dry-run" exits 2 with "the Incus client has no remote home"
//   "status --cluster home" exits 2 the same way
// TestResumeOfAFormingOperationIsBuiltFromTheTopology:
//   an unfinished record of ops.forms under remote:home resumes with --cluster home once the client has the remote too
```

- [ ] **Step 3: Run to see them fail**

Run: `go test ./module/ ./op/ ./runtime/ ./cli/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `ForTopology` and `Forms`.

- [ ] **Step 4: Implement the targets.** `ForTopology` reads the client's certificate and key as `ForRemote` does, and returns a target with `ID: "remote:" + name`, `Insecure: true`, the nodes' endpoints as `Addresses` and `Keeper: FileKeeper("")`. The comment on `Target.Insecure` says "an environment, and a real cluster before its remote exists". The core gives a topology's node that `Addresses` lacks its `Endpoint()`. `Rehome` moves each kept document from `t.ID` to the certificate's fingerprint, computed as `Server.Fingerprint` is, when `t.ID` starts with `remote:`.

- [ ] **Step 5: Implement the naming.** The unfinished check of `operate.go:239` also looks under `"remote:" + target.Name` for a target that isn't virtual. `checkCluster` needs no change, since a target with an `ID` keeps its identity.

- [ ] **Step 6: Implement the CLI.** `startRemote(remote string, forms bool)`: when `forms` holds and the client has no such remote, `ForTopology(conf, remote, a.config.Topology)`, and otherwise `ForRemote(conf, remote, a.config.Topology)`. An operation's command passes `d.Forms()`. `virga operation resume` builds the target with `ForTopology` when the record's `Cluster` is `"remote:" + remote`, whether or not the client has the remote by then.

- [ ] **Step 7: Run the tests**

Run: `go test ./module/ ./op/ ./runtime/ ./cli/ ./cluster/ ./incusos/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` for each.

- [ ] **Step 8: Commit**

```bash
git add module op runtime && git commit -m "runtime: Build a target from a topology before its remote exists"
git add cli && git commit -m "cli: Let an operation that forms a cluster name a remote the client lacks"
```

### Task 23: Bootstrap adds the cluster's remote

**Files:**
- Modify: `cluster/bootstrap.go:61` (`planBootstrap`, the spec), `cluster/join.go:351` (`scopeOf`'s refusal), `cluster/remove.go:297-390` (`saveConfig`)
- Test: `cluster/bootstrap_test.go:269`, `cluster/remove_test.go:248`

**Interfaces:**
- Consumes: `Target.Rehome`, `Spec.Forms` from Task 22.
- Produces: `func remoteStep(c *model.Cluster, nodes []string) plan.Step`, named `add the client's remote`, and `func addRemote(ctx context.Context, a *plan.Action, c *model.Cluster, founder string, nodes []string) error`.

- [ ] **Step 1: Write the tests.**

`TestBootstrapARealCluster`: `nodes(3)` with `incusos.From(c).Virtual = false`. Every gate holds and `entryNames(p)` ends with `step add the client's remote`. With `Virtual` true the plan has no such step. `TestBootstrapGates`' nil-topology case expects `bootstrap needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses`.

`TestAddTheRemote`, with `t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())`, a fake founder whose `/1.0` answers a certificate, and `action(&module.Target{Name: "home", ID: "remote:home", Config: path, Keeper: keeper})`:

```go
// remoteOf(t, path, "home").Addrs == []string{"https://10.0.0.11:8443", "https://10.0.0.12:8443", "https://10.0.0.13:8443"}
// its Protocol is "incus" and its AuthType api.AuthenticationMethodTLS
// servercerts/home.crt holds the founder's certificate, mode 0600
// the remote "other" that writeConfig put there is unchanged
// what the keeper had under remote:home is under the certificate's fingerprint
```

A second case starts with no `config.yml` and ends with one, mode 0600. A third runs the step twice and finds the same file.

`TestAddTheRemoteLeavesAnotherClustersRemote`: `config.yml` has `home` at `https://192.0.2.1:8443`. `Do` fails, `plan.IsFinal(err)`, the error names `incus remote remove home`, and `remoteOf(t, path, "home")` is as it was.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./cluster/ -run 'TestBootstrap|TestAddTheRemote' 2>&1 | grep -E '^(FAIL|ok|---|#)' | head`
Expected: FAIL, the step is missing.

- [ ] **Step 3: Implement.** The spec gets `Forms: true`. `planBootstrap` adds `remoteStep` last when the cluster isn't virtual. Its `Do` reads the founder's `Environment.Certificate`, then loads the client's configuration at `a.Target.Config`. A remote of the target's name with other addresses is the final error of the test. Otherwise it sets the remote, writes `conf.ServerCertPath(name)` in a `servercerts` directory of mode 0700, saves, and calls `a.Target.Rehome`. `saveConfig` creates a file that doesn't exist yet, mode 0600. The step has no `Done`, since the model holds nothing of the client's configuration, and doing it again changes nothing.

- [ ] **Step 4: Run the tests**

Run: `go test ./cluster/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add cluster && git commit -m "cluster: Add a real cluster's remote as bootstrap's last step"
```

### Task 24: `virga incusos media`

**Files:**
- Create: `seed/real.go`, `seed/real_test.go`, `seed/inject.go`, `seed/inject_test.go`, `incusos/media.go`, `incusos/media_test.go`
- Modify: `release/store.go:205-217,418` (`ISO`, `isoFile`), `op/op.go`, `cli/operation.go:67` (`moduleCommand`), `cli/cli.go:145` (`exitCode`)
- Test: `release/store_test.go`, `cli/operation_test.go`

**Interfaces:**
- Consumes: the topology as given, `app.given`, from Task 21.
- Produces:
  - `func (s *release.Store) Raw(ctx context.Context, version, architecture string) (string, error)`, the release's `image-raw` file for the architecture, decompressed. `""` is the workstation's.
  - `func seed.Real(t *topology.Topology, node, clientCertificate string) (map[string][]byte, error)`.
  - `func seed.Tar(files map[string][]byte) ([]byte, error)`, a ustar archive, the names sorted, mode 0600.
  - `func seed.Inject(image io.ReaderAt, w io.WriterAt, tar []byte) error`, and `const seed.Partition = "seed-data"`.
  - In `op`:

```go
// Local is a command of a module that reaches no cluster and has no plan.
type Local struct {
	Name, Summary, Description string
	Examples                   []string
	Args                       []Arg
	Run                        func(ctx context.Context, in LocalInput, values map[string][]string) error
}

// LocalInput is what a local command works with.
type LocalInput struct {
	Topology *topology.Topology // as the setup gave it, with its hardware
	Store    *release.Store
	Out      io.Writer
}

// LocalOwner is a module with local commands.
type LocalOwner interface{ Locals() []Local }

// ErrRefused marks a local command's refusal, exit code 2.
var ErrRefused = errors.New("refused")
```

  - In `incusos`: `func (Module) Locals() []op.Local`, and

```go
type MediaOptions struct {
	Topology          *topology.Topology
	Node              string
	Release           string // "" is the newest on stable
	Architecture      string // "" is the workstation's
	Output            string // "" is <node>-<release>.img in the working directory
	Store             *release.Store
	ClientCertificate string // PEM
}

// Media writes the node's install image and returns its path.
func Media(ctx context.Context, o MediaOptions) (string, error)
```

- [ ] **Step 1: Write the seed's tests.** `gptImage(t, labels ...string) *os.File` writes a sparse file with a GPT of 512-byte sectors, its partitions 1 MiB each from sector 2048, labelled in order.

```go
// TestRealSeeds: a node with hardware.install and hardware.network gives exactly
//   install.yaml, network.yaml, incus.yaml and applications.yaml
//   network.yaml's dns.hostname is the node's name, dns.domain and time.timezone the topology's
//   a hostname the seed sets itself is kept
//   incus.yaml has apply_defaults false and the certificate under the name virga, type client
//   applications.yaml lists incus
//   with hardware.applications of gpu-support and incus, it lists incus, then gpu-support, each once
//   with hardware.update, hardware.provider and hardware.services set, update.yaml, provider.yaml
//   and services.yaml are there too, services.yaml with the OVN settings as given
// TestRealSeedsRefuse: an unknown node, and a node with no hardware.install, whose error says
//   "an image with no install seed runs from the stick and installs nothing"
// TestTar: bytes 257 to 262 are "ustar", and archive/tar reads the names back sorted
// TestInject: on gptImage(t, "esp", "seed-data", "root") the tar is at byte (2048+2048)*512,
//   and archive/tar reads it back from there
// TestInjectRefuses: a file with no GPT, gptImage(t, "esp", "other"), gptImage(t, "esp"),
//   and a tar of 2 MiB for the 1 MiB partition, each with nothing written
```

- [ ] **Step 2: Write the store's and the command's tests.**

`TestRaw` in `release/store_test.go`, built as the ISO's test is: an index with an `image-raw` file for `x86_64` and one for `aarch64`. `Raw(ctx, v, "aarch64")` is the decompressed second, and an architecture the release lacks is an error that names it.

`TestMedia` in `incusos`: a store whose release's raw image is `gptImage`'s bytes, gzipped. `Media` returns `<dir>/node-1-<release>.img`, and the tar at its seed partition has an `incus.yaml` that holds `o.ClientCertificate`.

`TestMediaRefuses`, each `errors.Is(err, op.ErrRefused)`: an output that exists, whose bytes are unchanged after, a node the topology lacks, a node with no `hardware.install`, and an empty `ClientCertificate`, which names `incus remote generate-certificate`. A failure after the output was created leaves no file.

`TestLocalCommand` in `cli`, with a local `echo` in the test module that takes a positional `word` and a flag `loud`: `virga ops --help` lists it, `virga ops echo hi --loud` passes both values and the topology as given, its `op.ErrRefused` exits 2, and `virga ops echo hi --cluster home` is a usage error.

- [ ] **Step 3: Run to see them fail**

Run: `go test ./seed/ ./release/ ./op/ ./incusos/ ./cli/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `seed.Real` and `op.Local`.

- [ ] **Step 4: Implement the seed.** `Real` builds the files from the node's `hardware` with IncusOS's own types, validates each that has a `Validate`, fills the three network fields of decision 8, and lists `incus` ahead of `hardware`'s applications, each once. `Inject` reads the GPT header at sector 1: the signature `EFI PART` at byte 0, the partition entries' first sector at byte 72, their count at byte 80 and an entry's size at byte 84. In the second entry the first sector is at byte 32, the last at byte 40 and the name at byte 56, 72 bytes of UTF-16LE. It refuses a label other than `seed-data` and a tar longer than the partition, and writes the tar at the first sector's byte.

- [ ] **Step 5: Implement the store, the command and the CLI.** `Raw` is `ISO` for the other file type and a given architecture. `Media` resolves the release with `Store.Resolve`, ensures it, builds the seeds, creates the output with `O_EXCL`, copies the raw image into it, injects the tar, and prints `wrote <path>: IncusOS <release> for <node>. Write the whole file to a USB stick`. The local command `media` takes the positional `node` and the flags `release`, `architecture` and `output`, and reads the certificate from the Incus client's `client.crt`. `moduleCommand` adds a command per `Local`, built from its `Args` as an operation's is, with no target flags, given `app.given` and the user's store. A module whose local shares a name with one of its operations or checks refuses to start, as section 9 says of an operation and a check. `exitCode` maps `op.ErrRefused` to 2.

- [ ] **Step 6: Run the tests**

Run: `go test ./seed/ ./release/ ./op/ ./incusos/ ./cli/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` for each.

- [ ] **Step 7: Commit**

```bash
git add seed release && git commit -m "seed: Write a real node's seeds into a raw image"
git add op cli && git commit -m "cli: Run a module's commands that reach no cluster"
git add incusos && git commit -m "incusos: Build a real node's install image"
```

### Task 25: The launcher

**Files:**
- Create: `adapter/adapter.go`, `adapter/build.go`, `adapter/adapter_test.go`
- Modify: `cmd/virga/main.go`, `virga.go`, `cli/cli.go:25` (`Config`), `runtime/run.go` (`Options`), `runtime/carry.go:110-121`, `runtime/layers.go:335,425,931`, `layer/key.go:148-158` (`Data`, the command's read)
- Test: `layer/key_test.go`, `runtime/carry_test.go`

**Interfaces:**
- Produces:
  - `const adapter.DirEnv = "VIRGA_DIR"` and `const adapter.Own = "hosaka.cc/virga"`.
  - `func adapter.Find(from string) (dir string, found bool)`.
  - `func adapter.Build(ctx context.Context, dir, cache string, stderr io.Writer) (binary string, err error)`, and `var adapter.ErrNoGo`.
  - `func adapter.CacheDir() string`, `$XDG_CACHE_HOME` or `~/.cache`, as `release.DefaultDir` finds it.
  - `cli.Config.Dir string`, `runtime.Options.Dir string` and `layer.Data.Dir string`: the directory a command spec's relative path is from, `""` for the working directory.

- [ ] **Step 1: Write the adapter's tests.** `repo(t) string` writes a module `example.test/repo/virga` in `<tmp>/repo/virga` whose `main.go` prints `one`, with no dependency, so nothing is fetched. The build tests skip without the go tool.

```go
// TestFind: from <tmp>/repo/tofu/modules it finds <tmp>/repo/virga, from <tmp> nothing
// TestFindPassesOverVirgasOwnCheckout: <tmp>/repo/work/virga has a go.mod of module hosaka.cc/virga.
//   from <tmp>/repo/work/virga/cli it finds <tmp>/repo/virga
//   with no adapter above, it finds nothing
// TestFindPassesOverADirectoryWithNoGoMod: an empty <tmp>/repo/work/virga is passed over too
// TestBuild: Build returns <cache>/virga/builds/<16 hex>/virga, and running it prints "one".
//   the build's directory and the binary are mode 0700
//   after main.go is edited to print "two", Build returns the same path and it prints "two"
// TestBuildOfTwoDirectories: two repos give two paths
// TestBuildFailsWithGosErrors: after a good build, main.go is made not to compile.
//   Build returns "" and an error, and stderr has a line that starts "./main.go:"
// TestBuildWithoutTheGoTool: with an empty PATH the error is adapter.ErrNoGo
// TestBuildsDontOverlap: two Builds of one directory at once both succeed
```

- [ ] **Step 2: Write the path's tests.**

`TestWantedReadsACommandFromItsDirectory` in `layer`: an operation whose spec's command is `scripts/do.sh`, with the file under a temporary directory and the test's working directory elsewhere. `Wanted` with `Data.Dir` set hashes it under the name `command scripts/do.sh`, and without `Dir` it fails.

`TestCommandRunsFromTheRunsDirectory` in `runtime`: with `Options.Dir` set, the command `do.sh` is the file in that directory, and the script's own `pwd` is the test's working directory.

- [ ] **Step 3: Run to see them fail**

Run: `go test ./adapter/ ./layer/ ./runtime/ 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: `no Go files in adapter`, and build failures on `Dir`.

- [ ] **Step 4: Implement `Find` and `Build`.** `Find` walks up from `from`. At each level a directory `virga` counts when its `go.mod` names a module other than `Own`. `Build` runs `go build -o <cache>/virga/builds/<hash>/virga .` in `dir` with `CGO_ENABLED=0`, the go tool's output to `stderr`, holding `syscall.Flock` on a file `lock` in the build's directory from before the build until it returns. It makes the build's directory with mode 0700, sets one that exists to it, and sets the binary to 0700 after each build. `<hash>` is the first 16 hex characters of the SHA-256 of `filepath.EvalSymlinks` of the absolute path. No go tool on `PATH` is `ErrNoGo`.

- [ ] **Step 5: Implement the launcher.** `cmd/virga/main.go`:

```go
func main() {
	cwd, err := os.Getwd()
	if err == nil {
		dir, found := adapter.Find(cwd)
		if found {
			launch(dir)
		}
	}

	virga.Run(virga.Setup{...}) // as today
}
```

`launch` builds with `adapter.Build(ctx, dir, adapter.CacheDir(), os.Stderr)`. On an error it prints `virga: building <dir>: <error>` and exits 1, or 2 for `ErrNoGo` with `building <dir> needs the go tool on PATH`. Otherwise it calls `syscall.Exec(binary, os.Args, append(os.Environ(), adapter.DirEnv+"="+dir))`.

- [ ] **Step 6: Carry the directory.** `virga.Run` reads `VIRGA_DIR`: when it is set, `cli.Config.Dir` is it and `cli.Config.Code` is `layer.NewHasher(dir)`. The CLI passes `Dir` to the run's `Options`. `runtime` sets `layer.Data.Dir` at its three sites, and `carry.go` joins a relative command path to `Options.Dir` when that is set, leaving `cmd.Dir` unset. `layer/key.go` reads the command's file from `Data.Dir` and keeps the input's name as the spec wrote the path.

- [ ] **Step 7: Run the tests and the lint**

Run: `go test ./adapter/ ./layer/ ./runtime/ ./cli/ . | grep -E '^(FAIL|ok|---)' && test/lint/engine-imports-no-module.sh && test/lint/cross-build.sh`
Expected: `ok` for each, and both scripts pass. If the import lint doesn't count `adapter` as the engine, add it to the script's list.

- [ ] **Step 8: Commit**

```bash
git add adapter && git commit -m "adapter: Find and build a repository's virga directory"
git add layer runtime cli virga.go && git commit -m "runtime: Resolve a command's path against the adapter's directory"
git add cmd && git commit -m "cmd/virga: Launch the build of the directory it finds"
```

### Task 26: `virga init`

**Files:**
- Create: `adapter/init.go`, `adapter/init_test.go`, `adapter/template/go.mod.tmpl`, `adapter/template/main.go.tmpl`, `adapter/template/cluster_test.go.tmpl`, `cli/adapter.go`, `cli/adapter_test.go`
- Modify: `cli/cli.go:197` (`root`), `cli/operation.go:21` (`ownNouns`)

**Interfaces:**
- Consumes: `adapter.DirEnv`, `adapter.Own` from Task 25, `topology.MustParse` from Task 21.
- Produces:

```go
type InitOptions struct {
	In      string // the directory virga/ is created in
	Name    string // the topology's name
	Version string // the Virga version to require, "" with Replace
	Replace string // a Virga checkout to replace it with, "" for none
	Stderr  io.Writer
}

// Init creates In/virga with one passing scenario and tidies its go.mod.
func Init(ctx context.Context, o InitOptions) error
```

`var adapter.ErrExists`. In `cli`, `var version = func() string`, the `Main.Version` of the build info.

- [ ] **Step 1: Write the templates.** `go.mod.tmpl`:

```
module {{.Module}}

go {{.Go}}

require hosaka.cc/virga {{.Version}}
{{if .Replace}}
replace hosaka.cc/virga => {{.Replace}}
{{end}}
```

`{{.Module}}` is `<the base name of In>/virga`, `{{.Go}}` the Go version of the running binary without its `go` prefix, and `{{.Version}}` is `v0.0.0` with a replacement.

`main.go.tmpl`:

```go
// Command virga is Virga with this repository's modules and topology.
package main

import (
	_ "embed"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

//go:embed topology.yaml
var topologyYAML []byte

var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
	Topology: topology.MustParse(topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered},
}

func main() { virga.Run(setup) }
```

`cluster_test.go.tmpl`:

```go
//go:build virga

package main

import (
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
)

// TestClusterForms starts the topology's cluster and checks that it is healthy.
func TestClusterForms(t *testing.T) {
	c := harness.Start(t, setup, cluster.Clustered, nil)

	c.Check(t, cluster.Healthy)
}
```

`topology.yaml` is `topology.Reference()` with `Name` set, through `YAML()`.

- [ ] **Step 2: Write the tests.**

`TestInit` in `adapter`, skipped without the go tool, with `Replace` the checkout the test runs in, `go list -m -f '{{.Dir}}'`, and `GOFLAGS=-mod=mod`, `GOPROXY=off`:

```go
// <in>/virga has go.mod, go.sum, main.go, topology.yaml and cluster_test.go
// topology.Load of topology.yaml has the name given
// "go vet -tags virga ." passes in it
// adapter.Find(<in>) finds it
```

`TestInitRefusesADirectoryThatExists`: `adapter.ErrExists`, and a file that was in `<in>/virga` is unchanged. `TestInitRemovesWhatItWroteWhenTidyFails`: with `Version: "v0.0.0-nope"` and `GOPROXY=off`, `Init` fails and `<in>/virga` doesn't exist.

In `cli`: `TestInitNeedsAVersion`, where `version` returns `(devel)`, then `v0.3.1+dirty`, and `virga init` exits 2 and names `--virga`. `TestInitInsideAnAdapter`, where `VIRGA_DIR=/x/virga` makes it exit 2 with `this repository has virga/ already, at /x/virga`. `TestInitRefusesABadName`, where `--name 'Not A Name'` exits 2 with the topology's own reason.

- [ ] **Step 3: Run to see them fail**

Run: `go test ./adapter/ ./cli/ -run TestInit 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `adapter.Init`.

- [ ] **Step 4: Implement.** `Init` refuses an existing `In/virga`, writes the four files, runs `go mod tidy` there with its output to `Stderr`, and removes the directory when a step fails. The command is `virga init [--name <name>] [--virga <checkout>]`, with no target flags. `--name` defaults to the working directory's base name in lower case, each character outside `a-z`, `0-9` and `-` replaced by `-`. It prints `created virga/ with the topology <name> and one scenario. virga test runs it`. Its help says what each file is for, section 7.1's table.

- [ ] **Step 5: Run the tests**

Run: `go test ./adapter/ ./cli/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` twice.

- [ ] **Step 6: Commit**

```bash
git add adapter cli && git commit -m "cli: Create a virga directory with one passing scenario"
```

### Task 27: `virga test`

**Files:**
- Create: `adapter/test.go`
- Modify: `cli/adapter.go`, `cli/cli.go:197`, `cli/operation.go:21`
- Test: `adapter/adapter_test.go`, `cli/adapter_test.go`

**Interfaces:**
- Produces:

```go
type TestOptions struct {
	ReuseStale     bool
	Args           []string // go test's own flags
	Stdout, Stderr io.Writer
}

// Test runs the scenarios of dir and returns go test's exit code.
func Test(ctx context.Context, dir string, o TestOptions) (int, error)
```

- [ ] **Step 1: Write the tests.** In `adapter`, on `repo(t)` with a `scenario_test.go` behind `//go:build virga` whose `TestScenario` prints `reuse=` and `cgo=` with the values of `VIRGA_REUSE_STALE` and `CGO_ENABLED`, and a `TestFails` that fails when `FAIL_IT` is set:

```go
// TestTestRunsTheScenarios: code 0, stdout has "--- PASS: TestScenario", "reuse=" and "cgo=0"
//   with ReuseStale: "reuse=1"
//   with FAIL_IT set: code 1
//   with Args {"-run", "TestNone"}: code 0 and no "TestScenario" in stdout
// TestTestWithoutTheTagRunsNothing: a plain "go test ./..." in the directory runs no scenario
```

In `cli`: `TestTestNeedsAnAdapter`, where `virga test` without `VIRGA_DIR` exits 2 and names `virga init`. `TestTestTakesNoTarget`, where `--cluster home` is a usage error. `TestAModuleNamedTestIsRefused`, where a module named `test`, and one named `init`, makes the binary refuse to start with exit code 2.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./adapter/ ./cli/ -run 'TestTest|TestAModuleNamed' 2>&1 | grep -E '^(FAIL|ok|#)' | head`
Expected: build failures on `adapter.Test`.

- [ ] **Step 3: Implement.** `Test` runs `go test -tags virga -count=1 -p 1 -timeout 120m -v <Args> ./...` in `dir`, with `CGO_ENABLED=0` and, with `ReuseStale`, `VIRGA_REUSE_STALE=1`. A cancelled context sends the process SIGINT and kills it 10 seconds later. The command is `virga test [--reuse-stale] [-- <go test flags>]`, with no target flags, and it returns `childExit{code}`. `ownNouns` gains `test` and `init`. Its help says the environment is the topology's unless `VIRGA_ENV` names another, and names `VIRGA_POOL`, `VIRGA_SECUREBOOT` and `VIRGA_RELEASE`.

- [ ] **Step 4: Run the tests**

Run: `go test ./adapter/ ./cli/ | grep -E '^(FAIL|ok|---)'`
Expected: `ok` twice.

- [ ] **Step 5: Commit**

```bash
git add adapter cli && git commit -m "cli: Run a virga directory's scenarios"
```

### Task 28: The system tests

**Files:**
- Create: `test/system/adapter_test.go`, `test/system/media_test.go`
- Modify: `test/system/layers_test.go:445` (the `named` step), `test/system/install_test.go`, `substrate/machine.go:105` (`AttachISO`), `install/install.go:391-445`

**Interfaces:**
- Consumes: `adapter.Find`, the launcher, `virga init`, `virga test`, `incusos.Media`, `release.ReadVerifiedIndex`, `release.Root`.
- Produces: `func (m *substrate.Machine) AttachDisk(device, pool, volume, bus string, bootPriority int) error`, a disk on the bus named, which `AttachISO` calls with `""`. `func install.Installed(ctx context.Context, m *substrate.Machine) error`, steps 3 and 4 of an install on any machine.

- [ ] **Step 1: Write `TestUpstreamIndexVerifies`** in `install_test.go`: `release.ReadVerifiedIndex(ctx, nil, release.Upstream, release.Root())` returns an index whose `Newest(release.StableChannel)` is a version. The root was checked against the live index by hand, decision 14, and this test keeps it proven. If it fails, stop and say so.

- [ ] **Step 2: Extend `TestLayers`' `named` step.** After `virga env snapshot create mine`, take a second key as `fromHarness` starts a cluster, with `harness.Start` and `h.Snapshot(t, "mine")`, and find exactly one `mine` in `c.layers(t)`, with the harness's key.

- [ ] **Step 3: Write `TestAdapter`,** with the steps `build`, `init`, `scenario`, `stale` and `delete`.

- `build`: `go build -o <tmp>/bin/virga ./cmd/virga` with `CGO_ENABLED=0`, from the checkout.
- `init`: in `<tmp>/repo`, `<tmp>/bin/virga init --virga <checkout> --name <name(t)>` exits 0. Then the test writes `virga/note/note.go`, a package `note` whose `type Module struct{ hooked.Module }` embeds `hosaka.cc/virga/test/hooked`'s, and rewrites `main.go`'s module list to end with `note.Module{Module: hooked.Module{Label: "note"}}`.
- `scenario`: from `<tmp>/repo`, not from `virga/`, `<tmp>/bin/virga test` exits 0 and prints `--- PASS: TestClusterForms`. The child gets the state directory the other system tests use, and `VIRGA_POOL` and `VIRGA_SECUREBOOT` as the run has them.
- `stale`: `<tmp>/bin/virga env snapshot list --env <name>` shows `clustered` current. After a comment is appended to `virga/note/note.go` it shows it stale and names `package <tmp's base>/virga/note`, asserted as `TestLayers`' `stale` step asserts its package.
- `delete`: `<tmp>/bin/virga env delete <name>` exits 0. The cleanup removes the build's directory, `filepath.Dir` of what `adapter.Build` gives for `<tmp>/repo/virga`.

- [ ] **Step 4: Write `TestMedia`,** with the steps `machine`, `media`, `install` and `ready`.

- `machine`: a project, a bridge and one machine `node-1` with one data drive, made through `substrate` as `machine_test.go` makes its machine.
- `media`: a topology of the one node with `address: <the machine's address>`, `hardware.install.target.id: scsi-0QEMU_QEMU_HARDDISK_incus_root` and a `hardware.network` with the machine's MAC, its address with `/24`, a default route by the bridge and the three roles of section 5.4. `incusos.Media` with a certificate the test makes, `fake.ClientCertificate(t)`, and the newest stable release writes the image into a temporary directory.
- `install`: `Project.ImportISO` of the image, `AttachDisk("media", pool, volume, "nvme", 10)`, start, and `install.Installed` returns nil. Then stop, detach and start.
- `ready`: `GET https://<address>:8443/os/1.0` with the test's certificate answers within 10 minutes with `system_is_ready` true and `os_version` the release. A request with another certificate is refused.

**If Incus refuses an ISO volume on the `nvme` bus, or the node's console shows that it found no seed or can't install from a read-only device, stop.** Upstream's own tests attach the raw image by a host path with `io.bus=usb`, which SPEC 5.2 rules out for the substrate, so the way on is the user's to choose.

- [ ] **Step 5: Run the new tests, then the whole suite,** each in the background with its log in a file:

Run: `just system -run 'TestUpstreamIndexVerifies|TestMedia|TestAdapter' > "${TMPDIR:-/tmp}/virga-phase7-new.log" 2>&1`, then `grep -E '^(--- |FAIL|ok|PASS)'` on that file.
Expected: `--- PASS` for the three, and `ok`.

Run: `just system > "${TMPDIR:-/tmp}/virga-phase7-system.log" 2>&1`, then the same grep.
Expected: every test passes. Note each new test's time, the release and the Incus version, for Task 29.

- [ ] **Step 6: Commit**

```bash
git add substrate install && git commit -m "install: Watch an install on any machine"
git add test && git commit -m "tests: Build an adapter through the launcher and install a node from media"
```

### Task 29: SPEC.md

**Files:**
- Modify: `docs/SPEC.md`, `README.md` where it names `cmd/virga` as the only binary

Print one subsection at a time, `awk '/^#### <heading>/,/^####/' docs/SPEC.md`, never the file. Describe the code as it is now, with no history.

- [ ] **Step 1: Sections 4 and 5.**
  - 4.1: `golang.org/x/sys` and `smallstep/pkcs7` with their licenses and what each is for. 4.2: `cmd/virga` is the launcher, and `just check` cross-builds for darwin.
  - 5.1: the package `adapter`.
  - 5.2: a pool another create made first is taken, and a disk can be attached on a named bus.
  - 5.3: an index is verified against upstream's root before a real cluster's offer is read, decision 14.
  - 5.4 "The medium": the raw image's seed partition as `media` finds it, decision 13, and how the system test attaches it, decision 28.
  - 5.5: decision 9 in place of the open line on secrets. "Observing": decision 26, and the cluster module's part takes 60 seconds at worst, decision 20.
  - 5.6: "Waits" as decision 25 has them. "The operation record": the holder on macOS, the refusal of Task 2, and decision 12 in place of the paragraph that leaves it to phase 7. `Spec.Observe`, decision 15. "Detached operations": where a dead process's output is.
  - 5.7: decisions 22, 23 and 24, one `go list` per chain, the bound on `go list -m`, and the directory a command's path resolves against, decision 4.

- [ ] **Step 2: Sections 6 to 10.**
  - 6.1: `Spec.Forms`, `Spec.Observe` and a module's local commands.
  - 6.2: the part's `boot_id`, `in_progress` and `os_status`. The offer is read for the update alone. The storage steps as Task 12 has them. `virga incusos media <node>` in full: its flags, the seeds of decision 8, the refusals of Task 24. "What IncusOS does on an update" and the update's and the reboot's subsections: decisions 16 to 19, the gate of Task 13, the note of an up-to-date cluster.
  - 6.3: `pools_unread`, the notes of decision 21 with the line that said "whatever its status", an app deleted under its stop or start, and bootstrap's step 6 as Task 23 built it, with decisions 10 to 12.
  - 7.1: the launcher in full, decisions 1 to 4, with the contract-depth line removed, and that a `go build` of `cmd/virga` with nothing changed takes 0.09 s on the reference machine. The client configuration's key, decision 27.
  - 7.2: the bootstrap row as decision 10 has it, and decision 11.
  - 8.1: `address` and the six `hardware` seeds in the schema, decisions 7 and 8. 8.2: a build's directory, its mode and its lock.
  - 9: `virga test`, `virga init` and a module's local commands in the table, `test` and `init` among the names a module can't have, and `--reuse-stale`'s row.
  - 10.1: `topology.MustParse` and the embed in the example, decision 6. 10.2: a paragraph for phase 7's tests with the times Task 28 noted.

- [ ] **Step 3: Sections 11 to 15.**
  - 11.2: a real bootstrap, with step 6, `ForTopology` and the re-homing proven on fakes only. The two entries that waited for phase 7's fixes say the fixes are in.
  - 12: decision 11, with its reason: the console shows no fingerprint to compare.
  - 14, phase 7: **Proven by** with each test of this plan by name under the bullet it proves, the day, the commit and the release the system tests ran on. **Settles** answered by decisions 1, 12 and 4, and whether IncusOS installed from the read-only image. Phase 8's fixes gain the environment named `local`, and phase 9's Delivers a module's part in the seeds for `media`.
  - 15.2: upstream's root taken from Operations Center at `c4a46001` with its fingerprint, and what was verified on 2026-12-22: the root's SHA-256 matches, the live `index.sjson` verifies against it, and the chain is Root E1, Update E1, Update 2026 E1, with the signer valid until 2027-10-20, the seed partition's layout read at incus-os `464517a4`, that incus-osd installs from a read-only medium only with a seed, and that Incus attaches an ISO volume on the `nvme` bus as a read-only disk, read at 7.8.0.

- [ ] **Step 4: Check the references and the style**

Run: `grep -n 'Phase 7 \(brings\|writes\|decides\|settles\)\|until phase 7\|from phase 7\|comes with phase 7' docs/SPEC.md | cut -c1-160`
Expected: no line that still leaves something to phase 7.

Run: `just check`
Expected: every script passes.

- [ ] **Step 5: Commit**

```bash
git add docs README.md && git commit -m "docs: Describe the adapter, media and real topologies as built"
```
