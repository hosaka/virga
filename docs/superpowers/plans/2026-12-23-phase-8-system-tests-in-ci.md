# Phase 8: System Tests in CI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `just system` runs on a runner from two workflows, Test release by hand and Nightly on a schedule, on the release each names, with the store, the offer and the tests' choice of releases able to take a daily build, and with the four fixes section 14 lists.

**Architecture:** The runner is a host of its own with the Incus daemon installed, and the job runs on it, SPEC 3.3, so a workflow sets nothing up. The release store keeps, per release, the index in which it was the newest on a channel, and the offer serves that one. A package `test/pick` decides what a run takes and what it may delete from the store, and a command `test/ci` does the run's chores around `just system`: check the host, delete what an earlier run left, skip a build that passed, prune and summarize. Both workflows call one composite action that strings those together.

**Tech Stack:** Go 1.26.12, `github.com/lxc/incus/v7` (`client`, `shared/api`), Forgejo Actions on a `host` label, `just`, mise. No new dependency.

**Spec:** `docs/SPEC.md` section 14 "Phase 8: system tests in CI", which draws on sections 3.3, 5.2 "The pool" and "Secure Boot is a host setting", 5.3 "The release store", "The mirror" and "Updating in a test", 5.8, 5.9, 8.2 and 10.2 "In CI, from phase 8". Read the sections a task names before it. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`. This phase adds two packages under `test/`, `test/pick` and `test/ci`. Neither is imported by the engine or a module.
- Work on the branch `phase-8-system-tests-in-ci`, from `main`, never on `main`.
- **Every command that changes the runner or its hypervisor is a step the user runs or approves.** Such a step is marked **(user)**. An implementer never runs one on its own, and never starts or cancels a workflow run. An implementer may read the runner over SSH.
- **No committed file names a host, an address, hardware, a hypervisor or a person.** The commands for the user's machines are in `.local/phase-8-runner.md` of the main checkout, which is excluded from git through `.git/info/exclude` and goes away after the phase. Never print a runner's registration file, a token or a key.
- **Name the remote in every incus command,** `virga:` for test machines. A client's default remote may be a production cluster.
- **Nothing of this phase is run against a real cluster.** No command with `--cluster`, never `go run` or a fresh build with it, never `--yes` with it, never `model record --cluster`.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code.
- The engine imports no module, `test/lint/engine-imports-no-module.sh`. `release`, `install`, `env`, `fault`, `runtime` and `harness` are engine code.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values: the channels are `stable` and `daily`. A version is a timestamp such as `202612212004`, and two versions compare as strings. The skipped release is `202612182214`. The nightly starts at 21:15 UTC, upstream publishes at about 20:45. `just system` stops at 120 minutes. A release takes about 4.3 GB.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `tests:` for `test/`, `tools:` for `mise.toml`, `justfile` and `test/lint`, `ci:` for `.forgejo`, `docs:` for `docs/` and `AGENTS.md`. Every commit passes `just check` and `just test`.
- Unit tests only where logic is pure, a fake HTTP server is enough, or a temporary directory is. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`. Keep Bash output small: `go test` through `grep -E '^(FAIL|ok|---)'`, system tests in the background with their log in a file.

## Decisions this plan makes

1. **The job runs on the host, under a `host` label, on a runner registered for this repository alone.** SPEC 3.3 has the reasons. The label is `linux-amd64-incus`.
2. **The pool is Virga's own loop pool,** on a file system of its own mounted where Incus keeps loop files. The workstation covers an existing pool, so the two hosts cover both branches of `EnsurePool`. If the runner's first full run is much slower than the workstation's on this branch, Task 11 Step 3, the fallback is the whole disk as an existing pool and the variable `VIRGA_POOL`.
3. **A release's directory holds two kinds of index.** `index.sjson` stays the newest signed index that lists the release, refreshed whenever upstream lists it. `newest-<channel>.sjson` is the index in which the release was the newest on `<channel>`, written when a fetched index shows it so and never replaced by one that doesn't. That is the "keeps its stored index" fix: the file an offer needs is no longer the file a fetch overwrites.
4. **An offer names no channel.** It takes the channel on which the store holds the release as the newest, `stable` before any other, and gives the nodes that channel. A daily build is offered on `daily`.
5. **`VIRGA_CHANNEL` is the store's.** `release.Store.Channel` is the channel `Resolve` takes the newest of when no release is named, `stable` when empty. The harness and the system tests set it from `VIRGA_CHANNEL`. The CLI leaves it empty.
6. **What a run takes is decided in one place,** `test/pick`, used by the system tests and by `test/ci`. The workflow resolves the release once and gives it to the tests as `VIRGA_RELEASE`, so a build upstream publishes mid-run changes nothing.
7. **A run's channel, for pruning,** is `VIRGA_CHANNEL` when no release is named. For a named release it is `stable` when the release is on `stable`, else the first channel its stored index lists it on.
8. **The file of the build that passed is `passed-<channel>`,** beside `releases/` in `<cache>/virga/`, one line with the version. Every run that passes writes its channel's. Only a scheduled nightly reads one.
9. **A reinstall installs the release the environment's other nodes run,** records it as the environment's, and refuses while those nodes differ. `user.virga.release` stays the release the environment was installed or restored on: a restore already sets it to the layer's, and nothing is hooked into the update itself, which is a module's. Task 12 rewords SPEC.md to this, phase 8's bullet included.
10. **The firmware's version comes from a command the repository's variable names,** `VIRGA_FIRMWARE_COMMAND`, SPEC 3.3. Incus and QEMU come from the Incus API.
11. **Both workflows call one composite action,** `.forgejo/actions/system`, so the steps exist once. Checkout and mise stay in each workflow, since an action can't read a secret.
12. **The workflows are proven from the branch, apart from the schedule.** If the forge only starts workflows that are on the default branch, the workflow files and the action go to `main` first in a pull request of their own, and Task 11 says so in the main pull request. Forgejo fires `schedule` for a workflow on the default branch alone, so the scheduled nightly is proven last, Task 11 Step 10, once `nightly.yml` is on `main` by either route.

## Review Focus

- **`VIRGA_CHANNEL` names a channel upstream doesn't list,** a typo such as `dayli`. The run fails before any test with a line that names the channel and the channels the index has. Tests in Tasks 6 and 7.
- **The `release` input is mistyped or hostile.** It reaches the tools through the environment and never inside a `run:` line, and a value that isn't a version fails `test/ci taken` with the store's own refusal. Test in Task 7, and a check of the YAML in Task 10.
- **The store holds a release's directory with no index,** as a download cut short leaves it. Picking the older release and pruning pass over it. Test in Task 6.
- **The `passed-<channel>` file is empty, has a trailing newline or names a version that isn't the newest.** The nightly runs. Only an exact match of the newest build skips. Test in Task 9.
- **`test/ci clean` finds nothing, or a project that isn't Virga's.** It exits 0 and touches nothing it doesn't own. System test in Task 9.
- **`TestCIClean` runs where someone keeps environments of their own,** a developer's machine, or mid-suite where the earlier tests' logs are. It never deletes an environment it didn't make: it skips with a line that says why. It never removes the suite's state directory: `clean` gets a `TMPDIR` of the test's own. Both are in the test of Task 9.

---

### Task 1: The runner

Sets the runner up as SPEC 3.3 says and proves it with a few system tests. The exact commands for the user's machines are in `.local/phase-8-runner.md`, sections 1 to 7. Read that file and SPEC 3.3 first.

**Files:**
- Modify: nothing. `docs/SPEC.md` already has section 3.3 and the two lines that name it, committed on the branch.
- Create: nothing in the repository

**Interfaces:**
- Produces: a runner with the label `linux-amd64-incus`, the `virga` remote for the user its jobs run as, and the value of `VIRGA_SECUREBOOT` its firmware takes, which Tasks 10 to 12 use.

- [ ] **Step 1: Start from the branch the planning session left.** `phase-8-system-tests-in-ci` holds SPEC 3.3 and this plan as its first two commits.

```bash
git switch phase-8-system-tests-in-ci && git log --oneline -2
```

Expected: `docs: Plan phase 8` above `docs: Say what a runner for the system tests needs`.

- [ ] **Step 2: Read the runner, change nothing.** Over SSH: the distribution, `ls -l /dev/kvm`, memory, the disks and whether Incus is there. Expected: `/dev/kvm` exists, the memory and the CPUs are those of SPEC 3.3's table, a second disk for the pool is unused, no Incus.

- [ ] **Step 3 (user): The pool's file system.** `.local/phase-8-runner.md` section 1. Expected: a file system of a little over 200 GiB mounted where Incus keeps its loop files.

- [ ] **Step 4 (user): Incus.** Section 2. Expected: `incus version` gives 7.0 or newer for client and server, `incus info virga:` names the `qemu` driver, and no network or pool exists: `incus network list virga: -f csv | grep -c YES` prints 0 managed networks and `incus storage list virga: -f csv | wc -l` prints 0.

- [ ] **Step 5: Confirm what the Incus package brings.** Read-only, the command is in section 2: list the package's files for its QEMU binary, its firmware files and swtpm. Expected: all three come from the Incus package and none from a package of the distribution. If the firmware is a package of its own, `VIRGA_FIRMWARE_COMMAND` names that package in Step 10, and SPEC 3.3's line on the firmware is reworded in Task 12.

- [ ] **Step 6 (user): The tools the actions need.** Section 3.

- [ ] **Step 7 (user): The proof.** Section 4, its five runs in order. An implementer may read the logs. Expected:
  - the first run passes, its log has the line that says Virga created the pool `virga`, and the loop file is on the pool's file system
  - exactly one of the two `TestInstallNewestStable` runs passes. That value is this host's `VIRGA_SECUREBOOT`. The other fails with the error that names the setting, SPEC 5.2.
  - `TestSecureBootIsDetected`, `TestCLI` and `TestBootstrap` pass with it
  - afterwards the daemon holds no instance

- [ ] **Step 8: Record what was settled** in `.local/phase-8-runner.md`: the `VIRGA_SECUREBOOT` value, which package the QEMU and the firmware come from, the Incus, QEMU and firmware versions (`incus info virga:` and the firmware command of section 7), and how long `TestBootstrap` took beside its five to six minutes on the workstation. Task 12 puts the generic part in SPEC.md.

- [ ] **Step 9 (user): The Forgejo runner.** Section 6. Runner v13 takes its connection from `config.yaml`, so nothing here uses the deprecated `register` or a `.runner` file:
  - The user creates the runner in the repository's Settings, Actions, Runners, for this repository alone, and gets its UUID and its token.
  - `config.yaml` has the UUID under `server.connections` with `token_url: file:$CREDENTIALS_DIRECTORY/token.txt`, `runner.capacity: 1`, a `runner.timeout` above the run's, and in `runner.labels` the one label `linux-amd64-incus:host`. It holds no secret, so an implementer may read it.
  - The unit has `LoadCredential=token.txt:/etc/forgejo-runner/token`.
  - The user writes the token file, mode 0600, with `install -m 0600 /dev/stdin` and no newline at its end: the runner reads the file as it is. An implementer never reads that file, and may read its mode and size.

  Expected: the service is active, its log has no token error, and the repository's runner list shows the runner idle with the label.

- [ ] **Step 10 (user): The repository's Actions variables.** Section 7: `VIRGA_SECUREBOOT` and `VIRGA_FIRMWARE_COMMAND`. `VIRGA_POOL` stays unset.

### Task 2: `just check` fails on a govulncheck finding

**Files:**
- Modify: `test/lint/govulncheck.sh`
- Create: `test/lint/govulncheck_test.go`

- [ ] **Step 1: Write the test.** `TestGovulncheckFailsOnAFinding` in package `lint_test`: put a `govulncheck` script that prints `Vulnerability #1: GO-0000-0000` and exits 3 first on `PATH` in a temporary directory, run `./govulncheck.sh` with `exec.Command`, and assert a non-zero exit. `TestGovulncheckPassesWithNone`: the fake exits 0, the script exits 0.

- [ ] **Step 2: Run to see it fail**

Run: `go test ./test/lint/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL in `TestGovulncheckFailsOnAFinding`.

- [ ] **Step 3: Implement.** The script runs `govulncheck ./...` with no `|| true`, and its first line no longer says non-fatal.

- [ ] **Step 4: Run the tests and the check**

Run: `go test ./test/lint/ | grep -E '^(FAIL|ok)'` then `just check 2>&1 | tail -3`
Expected: `ok`, and `just check` passes. If it reports a real finding, stop and report it, don't silence it.

- [ ] **Step 5: Commit**

```bash
git add test/lint && git commit -m "tools: Fail the check on a govulncheck finding"
```

### Task 3: An environment can't be named `local`

SPEC 7.1: the Incus client keeps the remote name `local` for itself.

**Files:**
- Modify: `env/plan.go` (`CheckTopology`), `cli/env.go:75` (create), `harness/harness.go:439` (`optionsFor`)
- Test: `env/plan_test.go`, `cli/cli_test.go`, `harness/harness_test.go`

**Interfaces:**
- Produces: `func env.CheckName(name string) error`, which refuses `local` with `an environment can't be named local, the Incus client keeps that remote name for itself`.

- [ ] **Step 1: Write the tests.**
  - `TestCheckNameRefusesLocal` in `env/plan_test.go`: `env.CheckName("local")` is an error that names `local`, `env.CheckName("lab")` is nil.
  - `TestEnvCreateRefusesTheNameLocal` in `cli/cli_test.go`, with the file's `run` helper and no `virga` remote configured: `run(t, nil, "env", "create", "local")` gives exit code 2, and stderr holds `can't be named local` and not the line that asks for the remote.
  - `TestOptionsForRefusesLocal` in `harness/harness_test.go`: with `VIRGA_ENV=local`, `optionsFor(top)` returns the same error.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./env/ ./cli/ ./harness/ -run 'Local' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL in the three.

- [ ] **Step 3: Implement.** `CheckTopology` calls `CheckName` on the topology's name. `virga env create` checks the name before it connects to the host and refuses as the command's other refusals do. `optionsFor` checks `o.env`.

- [ ] **Step 4: Run the tests**

Run: `go test ./env/ ./cli/ ./harness/ | grep -E '^(FAIL|ok)'`
Expected: `ok` for the three.

- [ ] **Step 5: Commit**

```bash
git add env && git commit -m "env: Refuse an environment named local"
git add cli harness && git commit -m "cli: Refuse to create an environment named local before reaching the host"
```

### Task 4: The store keeps the index a release was newest in

SPEC 5.3 "The release store", decision 3.

**Files:**
- Modify: `release/index.go`, `release/store.go` (`Ensure`), `release/mirror.go` (`Handler`, `StartMirror`), and the callers of `StartMirror` and `Handler`: `install/install.go`, `install/offer.go`
- Test: `release/index_test.go`, `release/store_test.go`, `release/mirror_test.go`

**Interfaces:**
- Produces:
  - `func (i *Index) On(channel string) []string`, the versions on a channel, newest first. `Stable()` becomes `On(StableChannel)`.
  - `func (i *Index) Channels() []string`, every channel the index has, sorted.
  - `func (s *Store) Newest(version, channel string) (*Index, error)`, the stored index in which `version` is the newest on `channel`: `newest-<channel>.sjson`, else `index.sjson` when it shows the same. Otherwise an error: `release <version> was never the newest on <channel> in an index the store at <dir> holds`.
  - `func (s *Store) OfferChannel(version string) (string, error)`, the channel `Newest` succeeds for, `stable` first, then the channels `index.sjson` lists the release on. The error names every channel tried.
  - `func (s *Store) Handler(version, channel string) http.Handler` and `func StartMirror(ctx context.Context, s *Store, version, channel, host string) (*Mirror, error)`. With `channel` empty the mirror serves `index.sjson`, as an install under the pin needs. With a channel it serves `Newest(version, channel)`.

- [ ] **Step 1: Write the tests,** with the fake upstream the store's tests already use. Three indexes: `first` lists `300` on `daily` and `200`, `100` on `stable`. `second` adds `400` on `daily` and `250` on `stable` above them. `third` lists `400` and `250` alone.
  - `TestIndexOn`: `first.On("daily")` is `[300]`, `second.On("stable")` is `[250 200 100]`, `first.Channels()` is `[daily stable]`.
  - `TestEnsureKeepsTheIndexAReleaseWasNewestIn`: `Ensure("200")` against `first`, then against `second`. `s.Index("200")` has `second`'s bytes, `s.Newest("200", "stable")` has `first`'s.
  - `TestNewestOfAReleaseUpstreamPruned`: `Ensure("300")` against `first`, then against `third`. `Ensure` returns the stored index with no error, `s.Newest("300", "daily")` has `first`'s bytes and `s.OfferChannel("300")` is `daily`.
  - `TestNewestFallsBackToTheStoredIndex`: a release directory that holds only `index.sjson` with `first`'s bytes, as a store from before this phase does. `s.Newest("200", "stable")` succeeds, `s.Newest("100", "stable")` is the error.
  - `TestOfferChannelPrefersStable`: `OfferChannel("200")` after `first` is `stable`. For `100` the error names `stable`.
  - `TestMirrorServesTheIndexOfItsChannel`: after the two `Ensure("200")` calls, a `Handler("200", "stable")` serves `first`'s bytes at `/os/index.sjson` and a `Handler("200", "")` serves `second`'s.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./release/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: a build failure, the names don't exist yet.

- [ ] **Step 3: Implement.** `Ensure` writes `index.sjson` as it does now, and for each channel the release carries in the fetched index, `newest-<channel>.sjson` when `idx.Newest(channel)` is the release. `path` refuses a served filename that starts with `newest-` as it refuses `index.sjson`. The two callers of `StartMirror` pass `""` for now, Task 5 changes the offer.

- [ ] **Step 4: Run the tests**

Run: `go test ./release/ ./install/ ./runtime/ ./harness/ | grep -E '^(FAIL|ok)'`
Expected: `ok` for each.

- [ ] **Step 5: Commit**

```bash
git add release install && git commit -m "release: Keep the index in which a release was the newest on its channel"
```

### Task 5: An offer takes the release's own channel

SPEC 5.3 "Updating in a test", decision 4.

**Files:**
- Modify: `install/offer.go`, `harness/harness.go:223` (the doc comment of `Offer`)
- Test: `install/offer_test.go`

**Interfaces:**
- Consumes: `Store.OfferChannel`, `Store.Newest`, `StartMirror` with a channel, Task 4.

- [ ] **Step 1: Write the tests,** in the style of the file's existing ones.
  - `TestOfferOfADailyBuildGivesTheNodesItsChannel`: a store that holds `300` as the newest on `daily`. After `Offer`, the fake node's update document has `channel: daily` and its provider the mirror's URL, and the mirror's `/os/index.sjson` is the index `Newest("300", "daily")` gives.
  - `TestOfferRefusesAReleaseThatWasNeverNewest`: `Offer` of `100` fails before a mirror starts and before a node is asked, and the error is `OfferChannel`'s.
  - The existing test of a stable offer still passes, with `channel: stable`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./install/ -run Offer 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL in the two new ones.

- [ ] **Step 3: Implement.** `Offer` calls `Store.Ensure`, then `Store.OfferChannel`, starts the mirror on that channel and gives the nodes that channel. `checkNewest` goes. The log line keeps its form with the channel taken.

- [ ] **Step 4: Run the tests**

Run: `go test ./install/ ./harness/ | grep -E '^(FAIL|ok)'`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add install harness && git commit -m "install: Offer a release on the channel it is the newest of"
```

### Task 6: The channel of a run, and the stable release before another

SPEC 10.2 "In CI", decision 5.

**Files:**
- Modify: `release/store.go` (`Store`, `Resolve`), `harness/harness.go:121` (the store) and `:439` (`optionsFor`), `test/system/install_test.go:19` (`store`)
- Test: `release/store_test.go`, `harness/harness_test.go`

**Interfaces:**
- Produces:
  - `Store.Channel string`, the channel `Resolve` takes the newest of when no release is named, `stable` when empty.
  - `func (s *Store) StableBefore(ctx context.Context, version string, skip []string) (string, error)`, the newest release on `stable` that is older than `version` and not in `skip`, among upstream's index and the store's releases. `""` and no error when there is none. When upstream can't be read it answers from the store alone.

- [ ] **Step 1: Write the tests.**
  - `TestResolveTakesTheChannelsNewest`: against `second` of Task 4, a store with `Channel: "daily"` resolves `""` to `400`, and one with no channel to `250`.
  - `TestResolveOfAChannelUpstreamLacks`: `Channel: "dayli"` gives an error that holds `dayli` and `daily, stable`.
  - `TestStableBefore`: against an index with `500` on `stable`, `400` on `daily` and `200`, `100` on `stable`, `StableBefore(ctx, "400", nil)` is `200`, with `skip` of `200` it is `100`, and for `100` it is `""`.
  - `TestStableBeforeTakesAStoredRelease`: upstream lists `400` and `300` alone, the store holds `200` with a stored index that has it on `stable`. `StableBefore(ctx, "300", nil)` is `200`.
  - `TestStableBeforePassesOverADirectoryWithNoIndex`: the store also holds an empty directory `250`. The answer is still `200`, with no error.
  - `TestOptionsForReadsTheChannel` in `harness/harness_test.go`: with `VIRGA_CHANNEL=daily`, `optionsFor(top).channel` is `daily`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./release/ ./harness/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: a build failure.

- [ ] **Step 3: Implement.** `Resolve` takes `idx.On(cmp.Or(s.Channel, StableChannel))` and names the index's channels when that is empty. The harness's `options` gains `channel string`, which `optionsFor` reads. `harness.Start` and the system tests' `store()` set `Channel` from `VIRGA_CHANNEL`.

- [ ] **Step 4: Run the tests**

Run: `go test ./release/ ./harness/ | grep -E '^(FAIL|ok)'` and `go vet -tags system ./test/system/ && echo vet-ok`
Expected: `ok`, `vet-ok`.

- [ ] **Step 5: Commit**

```bash
git add release && git commit -m "release: Resolve on a channel and find the stable release before another"
git add harness test/system && git commit -m "harness: Take the newest release of VIRGA_CHANNEL"
```

### Task 7: What a run takes

SPEC 10.2 "In CI", decisions 6 and 7.

**Files:**
- Create: `test/pick/pick.go`, `test/pick/pick_test.go`
- Modify: `test/system/install_test.go` (`unbooted`, `bootingStable` and their two callers at `:177` and `layers_test.go:781`), `test/system/env_test.go:48` (`testRelease`), `test/system/update_test.go`

**Interfaces:**
- Consumes: `Store.Channel`, `Store.Resolve`, `Store.StableBefore`, `Index.On`, Tasks 4 and 6.
- Produces, in package `pick`:
  - `var Unbooted = []string{"202612182214"}`, with the comment the list has today.
  - `type Run struct { Channel, Release, Older string }`. `Older` is `""` when no stable release is older.
  - `func For(ctx context.Context, s *release.Store, want string) (Run, error)`. `want` is `VIRGA_RELEASE`. With none, `Release` is the newest on `s.Channel` that isn't in `Unbooted`.
  - `func (r Run) Pair() (older, newer string, err error)`, which fails with `release <r.Release> has no stable release older than it, upstream or in the store, so a test that needs two releases can't run`.
  - `func Prune(stored []release.Stored, r Run) []string`, the versions to delete: those on `r.Channel` that are older than every release of `r` on that channel.

- [ ] **Step 1: Write the tests** in `pick_test.go`, against a fake upstream.
  - `TestForOnStable`: upstream has `202612192303`, `202612182214` and `202612151427` on `stable`. `For(ctx, s, "")` is `{stable 202612192303 202612151427}`: the pair passes over the skipped release.
  - `TestForOnDaily`: with `202612212004` on `daily` above them and `s.Channel = "daily"`, it is `{daily 202612212004 202612192303}`.
  - `TestForWhenTheNewestStableIsNewerThanTheNewestDaily`: `stable` has `600` and `200`, `daily` has `500`, `s.Channel = "daily"`. It is `{daily 500 200}`.
  - `TestForANamedDailyBuild`: `For(ctx, s, "202612202004")` with no channel set gives `Channel` `daily` and `Older` `202612192303`.
  - `TestForOfAReleaseWithNoneOlder`: `For(ctx, s, "202612151427")` has `Older` `""` and its `Pair()` is the error above.
  - `TestForRefusesWhatIsNoVersion`: `For(ctx, s, "x; rm -rf ~")` is an error and nothing is fetched or written.
  - `TestForOfAChannelUpstreamLacks`: `s.Channel = "dayli"` gives `Resolve`'s error.
  - `TestPrune`, a table: stored dailies `[10 20 30]` and stables `[5 15]` with `Run{daily 30 15}` gives `[10 20]`. Stored stables `[5 15 25]` with `Run{stable 25 15}` gives `[5]`. `Run{stable 25 ""}` gives `[5 15]`. A stored release whose `Channels` is empty is never in the answer.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./test/pick/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: a build failure.

- [ ] **Step 3: Implement `pick`.**

- [ ] **Step 4: Move the system tests onto it.** `unbooted` and `bootingStable` go. A helper `taken(t) pick.Run` in `test/system/install_test.go` calls `pick.For(t.Context(), store(), os.Getenv("VIRGA_RELEASE"))`. `testRelease()` becomes `testRelease(t)` and returns `taken(t).Release`, so a test that names no release takes the channel's newest. The tests that need two releases, `TestPinHoldsThePreviousStable`, `TestLayers` and `TestUpdate`, take `taken(t).Pair()` and fail with its error.

- [ ] **Step 5: Run the tests**

Run: `go test ./test/pick/ | grep -E '^(FAIL|ok)'` and `go vet -tags system ./test/system/ && echo vet-ok`
Expected: `ok`, `vet-ok`.

- [ ] **Step 6: Run the system tests that changed,** on the workstation, in the background with the log in a file.

Run: `just system -run 'TestInstallNewestStable|TestPinHoldsThePreviousStable|TestUpdate' > "$TMPDIR/phase8-task7.log" 2>&1; grep -E '^(--- |FAIL|ok)' "$TMPDIR/phase8-task7.log"`
Expected: `ok`, about 20 minutes.

- [ ] **Step 7: Commit**

```bash
git add test/pick && git commit -m "tests: Decide in one place which releases a run takes"
git add test/system && git commit -m "tests: Take the release under test and the stable one before it"
```

### Task 8: A reinstall installs the release the others run

SPEC 14 "An environment's release follows an update", decision 9.

**Files:**
- Modify: `install/install.go` or a new `install/running.go`, `fault/fault.go:59` (`Reinstall`), `test/system/update_test.go`
- Test: `install/install_test.go`, `fault/fault_test.go`

**Interfaces:**
- Produces: `func install.Running(ctx context.Context, e *env.Env, o Options, except string) (string, error)`, the release the nodes report that aren't lost, whose machines run and that aren't `except`. `""` when none answers. An error that names two nodes and their releases when they differ: `<a> runs <x> and <b> runs <y>, finish the update before a reinstall`.

- [ ] **Step 1: Write the unit tests,** on the fake nodes the two packages' tests use.
  - `TestRunningIsWhatTheOthersReport`: two nodes at `200`, `Running(..., "node-3")` is `200`.
  - `TestRunningOfNodesThatDiffer`: nodes at `100` and `200` give the error with both names.
  - `TestRunningWithNoOtherNode`: a one-node environment gives `""` and no error.
  - `TestReinstallTakesTheOthersRelease` in `fault/fault_test.go`: an environment recorded at `100` whose other nodes report `200`. After `Reinstall`, the environment's release is `200` and the install was asked for `200`.

- [ ] **Step 2: Run to see them fail**

Run: `go test ./install/ ./fault/ -run 'Running|ReinstallTakes' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: a build failure.

- [ ] **Step 3: Implement.** `Reinstall` calls `Running` after `check`, and when it gives a release other than `e.Release` calls `e.SetRelease` before `install.Nodes`. A `Running` error fails the reinstall with nothing changed.

- [ ] **Step 4: Extend `TestUpdate`.** A step `reinstall` after the update's checks and before the reboot of node-2: kill node-3, remove it with `virga cluster remove`, reinstall it with `c.Reinstall`, and assert with `requireAtRelease` that it is on the newer release and that the opened environment's `Release` is the newer one. Then join it again, as `TestLoseANode` does, so the steps after it find three members. The step is expected to take about five minutes, most of it the one install and the join, which takes `TestUpdate` from about ten minutes to about fifteen. Note what it takes.

- [ ] **Step 5: Run the tests**

Run: `go test ./install/ ./fault/ | grep -E '^(FAIL|ok)'`, then `just system -run TestUpdate > "$TMPDIR/phase8-task8.log" 2>&1; grep -E '^(--- |FAIL|ok)' "$TMPDIR/phase8-task8.log"`
Expected: `ok`, and `TestUpdate` passes with the new step.

- [ ] **Step 6: Commit**

```bash
git add install fault && git commit -m "fault: Reinstall a node on the release the others run"
git add test/system && git commit -m "tests: Reinstall a node after an update"
```

### Task 9: The run's chores

SPEC 10.2 "In CI", decisions 8 and 10.

**Files:**
- Create: `test/ci/main.go`, `test/ci/ci.go`, `test/ci/ci_test.go`, `test/system/ci_test.go`

**Interfaces:**
- Consumes: `pick.For`, `pick.Prune`, `release.Store`, `substrate.Connect`, `env.List`, `env.ForceUnlock`, `env.Delete`.
- Produces: `go run ./test/ci <command>`, which reads `VIRGA_CHANNEL` and `VIRGA_RELEASE` as the tests do. Each command exits 0 or 1 and prints its failures on stderr.

| Command | Does |
|---|---|
| `check` | Opens `/dev/kvm` for reading and writing and connects to the `virga` remote. On a failure prints the cause and `this runner isn't set up for the system tests, see docs/SPEC.md section 3.3`. |
| `clean` | For every environment `env.List` gives: `env.ForceUnlock`, then `env.Delete`, one line each. Then removes `$TMPDIR/virga-system`. Touches nothing `env.List` doesn't give. It is for a runner, where every environment is a run's, SPEC 10.2. Its help says it deletes every environment on the `virga` remote and is never to be run on a machine someone keeps environments on. |
| `taken [--skip-passed]` | Prints `channel=`, `release=`, `older=` and `skip=` lines, the form `$GITHUB_OUTPUT` takes. `skip=true` only with `--skip-passed` and a `passed-<channel>` file whose trimmed content is exactly the release. |
| `passed` | Deletes from the store what `pick.Prune` gives, one line each, then writes `passed-<channel>` with the release and a newline. |
| `summary` | Prints markdown: the release tested, its channel, the older release, `GITHUB_SHA`, the server's Incus version and its QEMU version from the Incus API, and the output of `sh -c "$VIRGA_FIRMWARE_COMMAND"`, `unknown` when the variable is unset or the command fails. |

In `ci.go`, so the logic is testable apart from `main`:
- `func passedFile(channel string) string`, `filepath.Join(filepath.Dir(release.DefaultDir()), "passed-"+channel)`.
- `func skips(file, version string) bool`.
- `func taken(ctx context.Context, s *release.Store, want string, skipPassed bool, w io.Writer) error`, the `taken` command.
- `func passed(ctx context.Context, s *release.Store, want string, w io.Writer) error`, the `passed` command.
- `func summary(r pick.Run, commit string, server *api.Server, firmware string) string`.

- [ ] **Step 1: Write the unit tests** in `ci_test.go`.
  - `TestSkips`, a table on a temporary file: content `202612212004\n` and version `202612212004` is true. An empty file, a missing file, `202612202004\n` and `202612212004 extra` are false.
  - `TestPassedFileIsBesideTheStore`: with `XDG_CACHE_HOME=/xdg`, `passedFile("daily")` is `/xdg/virga/passed-daily`.
  - `TestSummary`: the text holds each of the six values, and `unknown` for an empty firmware.
  - `TestTakenPrintsOutputLines`: against a fake upstream, the command's output is four `key=value` lines and nothing else.
  - `TestPassedPrunesAndRecords`: a temporary store with dailies `10 20 30` and `VIRGA_RELEASE=30`. Afterwards the store holds `30` alone on `daily`, and `passed-daily` is `30\n`.

- [ ] **Step 2: Write the system test** in `test/system/ci_test.go`. `clean` deletes every environment on the daemon, and this test runs inside `just system` on a developer's machine, so it guards both things `clean` removes:
  - **It skips when the daemon holds an environment it didn't make.** Before it creates anything, `env.List` on the host. When that isn't empty: `t.Skipf("the virga remote holds environments this test didn't make (%s), and test/ci clean would delete them", names)`.
  - **It runs `clean` with `TMPDIR` set to `t.TempDir()`,** so the `virga-system` directory `clean` removes is the test's own, and the state directory `TestMain` keeps the suite's logs in stays. The test makes `<its TMPDIR>/virga-system/state/marker` first.
  - `TestCIClean` then creates a one-node environment and doesn't delete it, takes its lock as another holder would, and makes an Incus project that isn't Virga's, deleted when the test ends. After `go run ./test/ci clean`: the environment is gone, the other project is there, the marker is gone, and `os.Getenv("XDG_STATE_HOME")`, the suite's state directory, still exists. A second run of `clean` exits 0 and prints nothing.

- [ ] **Step 3: Run to see them fail**

Run: `go test ./test/ci/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: a build failure.

- [ ] **Step 4: Implement.**

- [ ] **Step 5: Run the tests**

Run: `go test ./test/ci/ | grep -E '^(FAIL|ok)'`, then `just system -run TestCIClean 2>&1 | grep -E '^(--- |FAIL|ok)'`
Expected: `ok` for both, and `TestCIClean` ran: a `--- SKIP` isn't a pass. Where the workstation holds environments someone keeps, leave them, say that the test skipped there, and let the runner's first run prove it, Task 11 Step 2.

- [ ] **Step 6: Commit**

```bash
git add test/ci test/system && git commit -m "tests: Add the chores a run does around the system tests"
```

### Task 10: The two workflows

SPEC 10.2 "In CI", decisions 1, 11 and 12.

**Files:**
- Create: `.forgejo/actions/system/action.yml`, `.forgejo/workflows/test-release.yml`, `.forgejo/workflows/nightly.yml`, `test/lint/workflow-inputs.sh`

**Interfaces:**
- Consumes: `go run ./test/ci`, Task 9. The label `linux-amd64-incus` and the variables `VIRGA_SECUREBOOT`, `VIRGA_POOL` and `VIRGA_FIRMWARE_COMMAND`, Task 1.

- [ ] **Step 1: Write the lint first.** `test/lint/workflow-inputs.sh` fails when a `run:` block under `.forgejo/` holds `${{ inputs.`, `${{ github.event.inputs.` or `${{ vars.`. Run it: it passes on the tree as it is.

- [ ] **Step 2: Write the action.** Every value reaches a step through `env:`.

```yaml
name: System tests
description: Run just system on a runner set up as docs/SPEC.md section 3.3 says
inputs:
  channel:
    description: The channel whose newest release is tested when none is named
    default: stable
  release:
    description: The release to test, empty for the channel's newest
    default: ""
  skip-passed:
    description: End before the tests when the release has passed already
    default: "false"
  secureboot:
    description: The host's VIRGA_SECUREBOOT
    default: ""
  pool:
    description: The host's VIRGA_POOL
    default: ""
  firmware-command:
    description: A command that prints the firmware's version
    default: ""
runs:
  using: composite
  steps:
    - name: Check the runner
      shell: bash
      run: go run ./test/ci check

    - name: Delete what an earlier run left
      shell: bash
      run: go run ./test/ci clean

    - name: Decide what the run takes
      id: taken
      shell: bash
      env:
        VIRGA_CHANNEL: ${{ inputs.channel }}
        VIRGA_RELEASE: ${{ inputs.release }}
        SKIP_PASSED: ${{ inputs.skip-passed }}
      run: |
        flag=""
        if [ "$SKIP_PASSED" = "true" ]; then flag="--skip-passed"; fi
        go run ./test/ci taken $flag | tee -a "$GITHUB_OUTPUT"

    - name: System tests
      if: steps.taken.outputs.skip != 'true'
      shell: bash
      env:
        VIRGA_CHANNEL: ${{ steps.taken.outputs.channel }}
        VIRGA_RELEASE: ${{ steps.taken.outputs.release }}
        VIRGA_SECUREBOOT: ${{ inputs.secureboot }}
        VIRGA_POOL: ${{ inputs.pool }}
      run: |
        set -o pipefail
        mkdir -p artifact
        just system 2>&1 | tee artifact/system.log

    - name: Prune the store and record the pass
      if: success() && steps.taken.outputs.skip != 'true'
      shell: bash
      env:
        VIRGA_CHANNEL: ${{ steps.taken.outputs.channel }}
        VIRGA_RELEASE: ${{ steps.taken.outputs.release }}
      run: go run ./test/ci passed

    - name: Summarize the failure
      if: failure()
      shell: bash
      env:
        VIRGA_CHANNEL: ${{ steps.taken.outputs.channel }}
        VIRGA_RELEASE: ${{ steps.taken.outputs.release }}
        VIRGA_FIRMWARE_COMMAND: ${{ inputs.firmware-command }}
      run: |
        mkdir -p artifact
        go run ./test/ci summary | tee artifact/summary.md
        cp -r "${TMPDIR:-/tmp}/virga-system/state" artifact/state 2>/dev/null || true

    - name: Keep the failure's output
      if: failure()
      uses: https://code.forgejo.org/forgejo/upload-artifact@5d5d22a31266ced268874388b861e4b58bb5c2f3 # v4.3.1
      with:
        name: system-tests
        path: artifact
```

- [ ] **Step 3: Write the two workflows.** Both have the same job, apart from what they pass to the action:

```yaml
concurrency:
  group: system-tests
  cancel-in-progress: false

jobs:
  system:
    name: System tests
    runs-on: linux-amd64-incus
    timeout-minutes: 170
    steps:
      - name: Checkout
        uses: https://code.forgejo.org/actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

      - name: Install tools
        uses: https://github.com/jdx/mise-action@7e2b3c3d1450331892809a84e22e30e3f52c1e92 # v5.5.0
        env:
          MISE_GITHUB_TOKEN: ${{ secrets.MISE_TOKEN }}

      - name: Run
        uses: ./.forgejo/actions/system
        with:
          secureboot: ${{ vars.VIRGA_SECUREBOOT }}
          pool: ${{ vars.VIRGA_POOL }}
          firmware-command: ${{ vars.VIRGA_FIRMWARE_COMMAND }}
```

  - `test-release.yml`: `name: Test release`, `on: workflow_dispatch` with one input, `release`, type string, not required, described as `An IncusOS version to test, a daily build included. Empty for the newest stable release.` It adds `release: ${{ inputs.release }}` to the action's `with`.
  - `nightly.yml`: `name: Nightly`, `on:` a `schedule` of `cron: '15 21 * * *'` and `workflow_dispatch`. It adds `channel: daily` and `skip-passed: ${{ github.event_name == 'schedule' }}`.

- [ ] **Step 4: Run the checks**

Run: `test/lint/workflow-inputs.sh && just check 2>&1 | tail -3`
Expected: both pass, arbitre's lint of the workflows included. Then put a `${{ inputs.release }}` inside a `run:` line of the action, see the lint fail, and take it out again.

- [ ] **Step 5: Commit**

```bash
git add test/lint && git commit -m "tools: Keep workflow inputs out of run lines"
git add .forgejo && git commit -m "ci: Run the system tests from two workflows"
```

### Task 11: Prove it on the runner

SPEC 14 "Proven by". Every run here is one the user starts, or approves the start of. An implementer reads the results. Push the branch first, when the user asks for it.

**Files:** none, apart from a throwaway branch in Step 8.

- [ ] **Step 1: `just system` on the workstation, on this branch.** In the background with its log in a file, the source left alone while it runs. Expected: it passes. Note its duration: `TestCIClean` and the new step of `TestUpdate` add to the 85 minutes of phase 7, and this figure, not that one, is what the runner is measured against. If the workstation holds environments of the developer's own, `TestCIClean` skips, and the log says so.

- [ ] **Step 2 (user): A run of Test release for the branch.** If the forge offers only the default branch's workflows, stop: decision 12 applies, and the user decides on the pull request of the workflow files. Expected: the run passes on the newest stable release. Note its duration, the releases in its log and what the store holds afterwards: the two stable releases it ran on, `ls` of the store on the runner.

- [ ] **Step 3: Compare the runner's duration with Step 1's.** `just system` stops at 120 minutes. When the run took more than a third longer than the workstation's, or ended within 15 minutes of the 120, the user chooses between more CPUs and the whole-disk pool, `.local/phase-8-runner.md`, and Step 2 runs again. Otherwise nothing changes. Record both durations for Task 12.

- [ ] **Step 4 (user): Test release with a daily build's version.** Expected: it passes, the log shows every environment on that build or on the newest stable release older than it, and `TestUpdate` updates from the stable release to the build. This settles whether a daily build installs under the pin.

- [ ] **Step 5 (user): Nightly, started by hand.** Expected: it runs the tests on the newest daily build and leaves one daily build in the store and `passed-daily` with its version.

- [ ] **Step 6 (user): Two runs at once.** Start Test release, then Nightly by hand while it runs. Expected: the second waits and then runs.

- [ ] **Step 7 (user): A cancelled run.** Cancel a run while `TestBootstrap` has its environment up. On the runner, `incus list virga: --all-projects -f csv -c n` shows its machines. The next run's `clean` step names the environment it unlocks and deletes, and its tests pass.

- [ ] **Step 8 (user): A run that fails.** On a throwaway branch, make `TestMachineLifecycle` fail with a `t.Fatal("made to fail")`, push it and run Test release for it. Expected: the run is red, nothing was deleted from the store, and its artifact has `system.log` with the failure, `summary.md` with the six values and the runs' logs under `state/`. Delete the branch.

- [ ] **Step 9 (user): A rerun of a failed nightly's build.** Once a newer daily is out, run Test release with the older build's version, from the store. Expected: it passes, and `TestUpdate` updates to that build, served from `newest-daily.sjson`.

- [ ] **Step 10: The schedule, once `nightly.yml` is on `main`.** Forgejo fires `schedule` only for a workflow on the default branch, so this step can't pass from the branch. It comes after decision 12's pull request of the workflow files, when there was one, and otherwise after the phase's pull request merges, and it is the one item of "Proven by" the phase's pull request leaves open, which its description says. After the first 21:15 UTC with `nightly.yml` on `main`: a scheduled run started by itself. Once a nightly has passed on a build, the scheduled run that finds the same build newest ends before its tests, with `skip=true` in its log, and the one after upstream lists a newer daily runs. Record the three runs in a comment on the pull request.

### Task 12: SPEC.md and AGENTS.md

**Files:**
- Modify: `docs/SPEC.md`, `AGENTS.md`

- [ ] **Step 1: SPEC.md,** one section at a time, each as built:
  - **3.3:** a last line `Checked on:` with the runner's distribution, the package its Incus comes from with what that package brings, Task 1 Step 5, and that it is a virtual machine. No host name and no hardware.
  - **5.2 "Secure Boot is a host setting":** the setting follows the firmware, and the firmware comes with the Incus package where that brings its own. The row for the setting the runner takes names that Incus package, not the distribution under it, beside what is already there.
  - **5.3 "The release store":** the two kinds of index and their file names, and that a store from before this phase works unchanged. "Updating in a test": an offer takes the channel the release is the newest on, `stable` first, and the refusal's new text.
  - **5.9 `Reinstall`:** it installs the release the other nodes run, records it, and refuses with nothing changed while they differ.
  - **5.3 "The pin" and 5.8,** where they say what an environment's release is: `user.virga.release` is the release the environment was installed or restored on, and a reinstall takes the release the other nodes run. An update doesn't change it.
  - **8.2:** a row for `passed-<channel>`, beside the release store.
  - **10.1:** `c.Offer` as it is now, if the section describes the stable-only refusal.
  - **10.2:** `TestCIClean`, with when it skips, and the new step of `TestUpdate` with their times, the system tests' total on the workstation as Task 11 Step 1 measured it, the run's time on the runner, and "Runs" for the system tests says in CI. The line "There is no CI for system tests yet" goes. "In CI" names `test/ci` and the action where it says what a run does.
  - **14, the bullet "An environment's release follows an update":** reworded to what is built, in the same words as 5.9, with its test.
  - **11 and 14:** phase 8's entry as built, with what it settled: the runner's `VIRGA_SECUREBOOT`, how long `just system` takes there, whether a daily build installs under the pin, and whether Virga needed more of the job's environment than section 3.3 names.

- [ ] **Step 2: AGENTS.md.** In "Testing / validation", replace the last line with: system tests run on the developer's machine and on the CI runner, Test release is started by hand for a branch from the repository's Actions page with an optional `release`, Nightly runs by itself, and a run takes the runner for more than an hour so start one when a phase needs it, not per commit.

- [ ] **Step 3: Check**

Run: `just check 2>&1 | tail -3` and `grep -n 'no CI' docs/SPEC.md AGENTS.md`
Expected: the check passes and the grep finds nothing.

- [ ] **Step 4: Commit**

```bash
git add docs AGENTS.md && git commit -m "docs: Describe the system tests in CI as built"
```
