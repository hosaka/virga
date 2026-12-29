# Finding One's Way, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A new user is told what to do in a message they can copy from, sees which virtual clusters run and whose they are, and loses neither work done by hand nor a secret without being told.

**Architecture:** Six fixes that don't lean on each other. The largest records on an environment who last used its cluster, a person or a test, and has `harness.Start` refuse to replace a person's work. The list of environments reads their machines and a new key with the directory each was created from. The rest is text, a section of the help and one line in `.gitignore`.

**Tech Stack:** Go 1.26, cobra, the Incus client. No new dependency.

**Spec:** `docs/SPEC.md` sections 5.2 (the remote), 5.7 and 5.8 (layers, environments), 7.1 (`virga/`), 9 (command line) and 10.1 (scenarios). The feedback is the table below.

## Global Constraints

- `just check` and `just test` pass on every commit, and commits follow `CONTRIBUTING.md`: one per package, `<package>: Change XYZ`.
- Code comments are one line. No semicolons in prose. Nothing Virga prints names a file of its documentation.
- `env.Schema` stays `1`. An environment of v0.2.0 opens, lists and is tested on as before, with `-` for what it doesn't record.
- Nothing in `--format json` is renamed or dropped.
- Every incus command names the remote `virga:`. Nothing runs against a real cluster, and `virga-selfhosted` is left alone.

## Review Focus

1. **The loop of a failing test:** `virga test`, then `virga env shell` or `virga status` to look, then `virga test` again. It is never refused. Task 5.
2. **An operation that changed nothing,** a dry run, one a gate refused or one not confirmed, doesn't make the cluster a person's. Task 5.
3. **An environment of v0.2.0 or of another schema** is listed with its state, and `-` where nothing is recorded. Task 4.
4. **A `.gitignore` that ends without a newline or has CRLF lines** keeps its last rule, and gets no second `*.img`. Task 3.
5. **Work kept with `virga env snapshot create`** isn't deleted by the next test when the environment has to be created again. Task 5.

## The feedback and where it goes

| Entry | What it asks | Task |
|---|---|---|
| 2 | the command to copy stays on its own line | 1 |
| 3 | the refusal names `--cluster` for a real cluster | 1 |
| 14 | the modules have a section of their own in `virga --help` | 2 |
| 18 | `virga init` appends `*.img` to `.gitignore` | 3 |
| 23 | `virga env list` shows what runs, where it came from and how old it is | 4 |
| 29 | `virga test` doesn't replace a cluster built by hand without a word | 5 |

## Decisions this plan makes

- **Only the error of the missing remote keeps its line breaks.** It is the one text laid out over lines. Others get theirs from joined errors and from a command's output, which stay on one line.
- **`--cluster` is named only by a command that takes it.** `virga env list` works on the `virga` remote alone.
- **A test refuses, it doesn't ask.** `harness.Start` runs under `go test`, which has no terminal, and a plain `go test` has to be as safe as `virga test`. The refusal names three ways on: keep the work as a layer, use another environment, or `virga test --replace`, which sets `VIRGA_REPLACE=1`.
- **The tests keep the environment they have,** the topology's. There is no second one for a rehearsal.
- **What counts as work by hand:** an operation started on the command line, from the moment it changes the cluster, and `virga env shell` on a cluster no test has used since its layer was put there. A shell on what a test left is for looking, so it doesn't count. `virga env create`, `start`, `stop`, `rebuild` and `snapshot restore` don't either, since a layer holds what they leave.
- **A layer taken by hand counts too** when a test has to delete the whole environment, which takes its snapshots with it.
- **Where an environment came from** is the directory that holds `virga/`, or the working directory without one. Its age is that of its oldest machine, so an environment of v0.2.0 has one too.
- **The state is the second column,** `running`, `stopped` or `2 of 3 running`.

---

### Task 1: The message without a `virga` remote (entries 2 and 3)

**Files:** Modify `cli/cli.go`. Test `cli/cli_test.go`.

- [ ] **Step 1: Write the failing tests.** `TestNoVirgaRemote` in `cli/cli_test.go`, with a client configuration that has no `virga`:

```go
const add = "Error: the Incus client has no remote named virga, the only server Virga builds virtual clusters on. Add it once with:\n\n    incus remote add virga unix://\n"
const real = "\nA real cluster needs no such remote. --cluster <remote> names its own\n"
// {"env", "list"}, {"env", "show"}: exit code 2, stderr == add
// {"status"}, {"cluster", "healthy"}, {"model", "record", file}, {"cluster", "remove", "node-1"}: exit code 2, stderr == add+real
```

- [ ] **Step 2: Run** `go test ./cli -run TestNoVirgaRemote`. Expected: FAIL, stderr has `with:, ,     incus`.
- [ ] **Step 3: Implement.** `errorText(err error) string` is the error's own text when `errors.Is(err, substrate.ErrNoRemote)`, else `oneLine(err)`, and `Run` prints it. `app.start` adds the second paragraph to that error, `%w` first so its exit code stays 2.
- [ ] **Step 4: Run** `go test ./cli`. Expected: PASS.
- [ ] **Step 5: Commit** `cli: Keep a command to copy on its own line, and name --cluster`.

### Task 2: The modules in the help (entry 14)

**Files:** Modify `cli/cli.go`, `cli/operation.go`, `cli/help.go`. Test `cli/help_test.go`.

- [ ] **Step 1: Write the failing test.** `TestModulesHaveTheirOwnSection`: in `virga --help` the section `Modules:` comes after `Available Commands:`, lists `cluster` and every other module of the test's setup and nothing else, and `Available Commands:` lists none of them. `virga cluster --help` has no `Modules:`. `TestHelpSectionsAreHighlighted` gets `Modules:` for the root.
- [ ] **Step 2: Run** `go test ./cli -run Help\|Section`. Expected: FAIL, no `Modules:`.
- [ ] **Step 3: Implement.** One cobra group on the root, `modulesGroup = "modules"`, which `moduleCommand` sets as its `GroupID`. The usage template lists the commands with no group first and then each group under its title. A binary with no module that has a command has no such section.
- [ ] **Step 4: Run** `go test ./cli`. Expected: PASS.
- [ ] **Step 5: Commit** `cli: List the modules in a section of their own`.

### Task 3: An install image stays out of git (entry 18)

**Files:** Modify `adapter/init.go`, `cli/adapter.go`, `examples/*/.gitignore`. Test `adapter/init_test.go`, `test/system/adapter/adapter_test.go`.

**Interfaces:** Produces `func Init(ctx context.Context, o InitOptions) error`, unchanged, which also sees to `o.In/.gitignore`.

- [ ] **Step 1: Write the failing test.** `TestIgnoresImages`, a table over an internal `ignoreImages(dir string) error`, exported to the tests:

| `.gitignore` before | after |
|---|---|
| none | `# virga\n*.img\n` |
| `dist/\n` | `dist/\n# virga\n*.img\n` |
| `dist/` | `dist/\n# virga\n*.img\n` |
| `*.img\n`, `*.img`, `a\r\n*.img\r\n` | the same |
| `!*.img\n`, `/disk.img\n`, `# *.img\n` | the same with the two lines after it |

  In `TestInit` the file is there. In `TestInitRemovesWhatItWroteWhenTidyFails` and `TestInitRefusesADirectoryThatExists` it isn't.
- [ ] **Step 2: Run** `go test ./adapter -run 'Init|Ignores'`. Expected: FAIL, undefined `IgnoreImages`.
- [ ] **Step 3: Implement.** Init does it last, after `go mod tidy`, and only appends. When it fails, `virga/` is removed as for every failure. The help of `virga init` gets `It also adds *.img to the .gitignore beside virga/, unless the file has that line, since virga incusos media writes an install image into the working directory and one may hold a password or a key.` Exit code 1 reads `go mod tidy failed or .gitignore couldn't be written, and virga/ was removed`.
- [ ] **Step 4: The examples** get the same two lines, which `TestExamplesAreInits` holds equal across them, and a check there that each has `*.img`.
- [ ] **Step 5: Run** `go test ./adapter ./cli`. Expected: PASS.
- [ ] **Step 6: Commit** `adapter: Have git ignore install images`, `cli: Say that virga init touches .gitignore`, `examples: Ignore install images`.

### Task 4: `virga env list` says what runs and whose it is (entry 23)

**Files:** Modify `substrate/project.go`, `env/env.go`, `runtime/layers.go`, `cli/env.go`, `cli/snapshot.go`. Test `env/list_test.go`, `cli/env_test.go` (new), `runtime/layers_test.go`, `test/system/env/cli/cli_test.go`.

**Interfaces:**
- Produces in `substrate`: `type MachineSummary struct { Name string; Running bool; Created time.Time }`, `func (p *Project) Machines() ([]MachineSummary, error)`, one request for the project's instances.
- Produces in `env`: `Spec.From string` and `Env.From string`, the key `user.virga.from`. `Summary` gains `Machines int json:"machines"`, `Running int json:"running"`, `Created *time.Time json:"created"` and `From string json:"from"`.

- [ ] **Step 1: Write the failing tests.**
  - `TestListReadsTheMachines` in `env`: two machines, one `Running` and one `Stopped`, created at 10:00 and 09:00, and `user.virga.from` = `/srv/lab`. `Machines == 2`, `Running == 1`, `Created` is 09:00, `From == "/srv/lab"`. An environment with no machine and no key has 0, 0, nil and `""`. A project gone between its keys and its machines is passed over, as `TestListPassesOverAnEnvironmentThatIsGone` has it for its keys.
  - `TestEnvColumns` in `cli`: the header is `NAME, STATE, RELEASE, NODES, SUBNET, CREATED, FROM, LOCK`, and the state reads `running` for 3 of 3, `stopped` for 0 of 3, `2 of 3 running`, and `no machines` for 0 of 0. `CREATED` and `FROM` are `-` when unknown.
  - `TestOrigin` in `runtime`: `origin("/srv/lab/virga")` is `/srv/lab`, `origin("")` the working directory.
- [ ] **Step 2: Run** `go test ./env ./cli ./runtime -run 'List|EnvColumns|Origin'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The letters are `n S r N s c f l`. `CREATED` has the format of `virga env snapshot list`'s `TAKEN`. `recreate` passes `From`. `virga env show` gets `from`. The help says what the state means and that a test leaves its cluster running.
- [ ] **Step 4: The system test** `TestEnvCLI` asserts in its `list` step that the environment runs, was created within the hour and is from the working directory.
- [ ] **Step 5: Run** `go test ./env ./cli ./runtime ./substrate`. Expected: PASS.
- [ ] **Step 6: Commit** one per package: `substrate`, `env`, `runtime`, `cli`, `tests`.

### Task 5: A test doesn't replace work done by hand (entry 29)

**Files:** Modify `env/layers.go`, `env/use.go` (new), `runtime/operate.go`, `runtime/layers.go`, `harness/harness.go`, `adapter/test.go`, `cli/adapter.go`, `cli/operation.go`, `cli/shell.go`, `cli/snapshot.go`. Test beside each, and `test/system/adapter/adapter_test.go`.

**Interfaces:**
- Produces in `env`: `type Use struct { Command string json:"command"; Test bool json:"test"; Time time.Time json:"time" }`, `func (e *Env) Use() (*Use, error)`, nil when no one has used the cluster since its layer was put there, and `func (e *Env) SetUse(u *Use) error`, nil removing the key `user.virga.use`. `Env.Restored` removes it. `Summary.Use *Use json:"use"`.
- Produces in `runtime`: `Request.Begins func() error`, called once nothing refuses the operation any more and before it changes anything, not on a dry run. `Want.Test bool`, a test asks for the environment, and `Want.Replace bool`, it may replace work done by hand.
- Produces in `adapter`: `TestOptions.Replace bool`, which sets `VIRGA_REPLACE=1`.

- [ ] **Step 1: Write the failing tests.**
  - `runtime`, on a fake host: `Ensure` with `Test` on an environment whose use is `{virga cluster bootstrap, by hand}` is `ErrRefused`, sends no request that stops, restores or deletes, and its text has `virga cluster bootstrap`, `virga env snapshot create`, `VIRGA_ENV` and `virga test --replace`. The same for a named layer. With `Replace`, with the use a test's, with none, or without `Test`, it goes on.
  - `runtime`: `takenByHand` picks the named layers without inputs. `Ensure` with `Test` that has to create the environment again refuses while there is one, and names it.
  - `runtime`: `Begins` is called once by an operation that runs, before its first step, and by a carried one. It isn't by a dry run, one that a gate refuses and one that isn't confirmed.
  - `cli`: an operation on an environment sets the use to `virga <module> <operation>`, a resume to the same. `env shell` sets `virga env shell` when there is no use and no lock, and nothing over a test's.
  - `harness`: `VIRGA_REPLACE` is read as `VIRGA_REUSE_STALE` is, an error naming it for `maybe`.
  - `adapter`: `TestOptions{Replace: true}` gives the tests `VIRGA_REPLACE=1`.
- [ ] **Step 2: Run** `go test ./env ./runtime ./cli ./harness ./adapter`. Expected: FAIL, undefined names.
- [ ] **Step 3: Implement.** `Ensure` checks the use under the lock and before anything else changes, and with `Test` records the test's own right after the restore, so a build that fails leaves the cluster a test's. `virga env snapshot create` removes the use, since the work is a layer then. The refusal:

```
environment lab was last used by hand, by virga cluster bootstrap at 2026-12-29T14:02:11Z, and this test would replace its cluster. Keep it as a layer with virga env snapshot create <layer> lab, name another environment for the tests with VIRGA_ENV, or have them replace it with virga test --replace, which sets VIRGA_REPLACE=1
```

  The help of `virga test` says that the tests replace what is in the environment, when they refuse, and `--replace`.
- [ ] **Step 4: The system test** `TestAdapterInitAndTest` gets a step `by hand` after `scenario`: a `virga env shell -- true` on what the test left and then `virga cluster poweroff`. After the shell the use is still the test's. After the power-off `virga test` exits 1 with the refusal, and the machines are as they were.
- [ ] **Step 5: Run** `go test ./...`. Expected: PASS.
- [ ] **Step 6: Commit** one per package: `env`, `runtime`, `harness`, `adapter`, `cli`, `tests`.

### Task 6: Documents and proof

**Files:** Modify `docs/SPEC.md`, `docs/TESTING.md`, `README.md`.

- [ ] **Step 1: SPEC.md.** 5.2 the message, 5.7 what a test refuses, 5.8 the keys `user.virga.from` and `user.virga.use` and what the list shows, 7.1 and 9 `virga init` and `.gitignore`, 9 the help's sections and `--replace`, 10.1 `VIRGA_REPLACE`. TESTING.md: the changed steps of `TestEnvCLI` and `TestAdapterInitAndTest`. README.md: `virga init` and `.gitignore`.
- [ ] **Step 2: Run** `just check` and `just test`. Expected: both pass.
- [ ] **Step 3: Commit** `docs: Specify work by hand, the list of environments and the ignored image`.
- [ ] **Step 4: Prove it** at that commit: `just test system env adapter layer cluster update` and `just test example cluster-basic`. Each area passes.
- [ ] **Step 5: A review of the whole branch** by a fresh reviewer, one pass of fixes, and the areas they touch again.
