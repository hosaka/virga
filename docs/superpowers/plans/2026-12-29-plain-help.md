# Plain Help, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Someone who knows Incus and operating systems, but not Virga, understands every help text, error and generated file on the first read.

**Architecture:** Every help text is rewritten by one set of rules, and a test walks the whole command tree and holds them. Facts that belong to a module, what a check covers, what a column means and which commands its observation runs, are fields and one optional interface of the module, so the help is true for the modules that are loaded. No command changes what it does.

**Tech Stack:** Go 1.26, cobra. No new dependency.

**Spec:** `docs/SPEC.md` sections 9 (command line, "Help"), 5.4 and 5.5 (modules, observation), 6.1 and 6.2 (update, media), 7.1 (`virga/`), 8.1 (topology) and 10.1 (scenarios). The feedback is the table below.

## Global Constraints

- No command changes its behaviour: same requests, same exit codes, same files, same names in `--format json`. Only texts change.
- `just check` and `just test` pass on every commit, and commits follow `CONTRIBUTING.md`: one per package, `<package>: Change XYZ`.
- Every text is written with the simple-english skill: who does what, active voice, condition before command, a term explained before it is used, no semicolon and no dash as punctuation.
- "To keep: the facts themselves, which are thorough, the examples, the lists of exit codes, and the lists of columns as in `virga release list --help`." If a fact is about Virga's inside and nobody acts on it, only `docs/SPEC.md` keeps it. Every other fact stays in the help.
- Nothing Virga prints names a file of its documentation. Code comments are one line.
- The engine imports no module, `test/lint/engine-imports-no-module.sh`. So `virga status --help` learns about columns and commands from the modules, not from the cli.

## Review Focus

1. **A fact lost or turned around in the rewrite.** Every exit code, limit, order and condition of the old text is in the new one or in SPEC.md, and none is stronger than the code. Task 5.
2. **A binary with a module of one's own** that has no summary, no `Covers` and no column help still prints a whole help text, without an empty line or a gap. Task 1.
3. **A module that runs commands while it observes, not loaded:** the help promises GET requests alone. Loaded: it names the commands. Task 1.
4. **A copied example works.** The `hardware` example parses as a topology and gives seeds, and the scenario of the update compiles. Tasks 2 and 3.
5. **A script that matches on a text:** the first words of `ok` and `fail` lines, the ids and paths in errors and `usage` hints stay. Task 6.

## The feedback and where it goes

| Entry | What it asks | Task |
|---|---|---|
| 6 | a check's help says what it covers | 1 |
| 7 | `virga status --help` explains its columns, `NEXT` above all | 1 |
| 13 | "GET requests alone" is true for the loaded modules | 1 |
| 25 | the update's help and refusal say that a virtual cluster's update runs in a test, and how to write one | 2 |
| 16 | the end of `virga incusos media --help` | 3 |
| 15 | the same help lists what goes into `hardware`, with an example | 3 |
| 4, 5, 8, 10, 11 | the missing `virga/`, the files and versions of `virga init`, the comment in `main.go`, `go mod tidy` for another module | 4 |
| 30 | `virga test --help` says that it needs nothing prepared | 4 |
| 17 | every other help text and the errors | 5, 6 |
| 1, 11 | a tool pinned with mise and `go mod tidy` in the README | 7 |

## Decisions this plan makes

- **One word for one thing.** The words the output prints stay, and a text that uses one says what it is:

| Word | Said as |
|---|---|
| environment | a virtual cluster that Virga builds for tests |
| gate | a condition that has to be true before an operation changes anything |
| postcondition | a condition that has to be true once the operation is done |
| layer | the saved state of an environment at one point of its build |
| key | a hash of everything a layer is built from. A layer is current while its key matches, and stale after that |
| to observe | to read |
| a check holds | a check passes, as `ok` says. JSON keeps `holds` |
| passes a request to the others | every member can reach every other member |
| an environment of another schema | an environment that this version of Virga can't read |
| a decide test | a test that reads a saved state instead of a cluster |
| app, infrastructure | an instance that the cluster doesn't need, and one it needs, such as LINSTOR's controller |

- **The first paragraph says what the command does and what it changes.** Details follow under it, a topic per paragraph.
- **The limits the test holds:** a sentence has 32 words at most, a paragraph 6 lines, a line 90 characters. None of `;`, `—`, `gives no list`, `passes a request`, `another schema`, `decide test`, `seam` is in a help text.
- **What every operation shares is said once, by the cli,** under the operation's own description: it prints a plan first, a gate that fails stops it, a real cluster needs a confirmation, and `--dry-run` changes nothing.
- **Checks and columns carry their own help.** `model.NamedCheck` gets `Summary` and `Covers`, `module.Column` gets `Help`. Without them the help has the name alone, so a module of someone's own still builds and works.
- **A module says itself that it runs commands,** by the optional interface `module.Executor`. Only ovn does.
- **The examples of `virga incusos update` name a real cluster,** `--cluster home`, since the command without it is always refused outside a test.
- **The errors that are rewritten** are those a person meets on the command line and that are compressed or use an unexplained word, about 40. Errors that wrap another with a name before it, those of the Go interface for people who write modules, and the text of plans, which lot 1 rewrote, stay.
- **`virga/topology.yaml` starts with a comment** that says what a real cluster adds, and `virga/main.go` has one on adding a module.

---

### Task 1: Checks, columns and what an observation runs (entries 6, 7 and 13)

**Files:** Modify `model/check.go`, `module/module.go`, `cluster/module.go`, `incusos/module.go`, `linstor/module.go`, `ovn/module.go`, `cli/status.go`, `cli/operation.go`, `cli/model.go`. Test `cli/help_test.go`, `ovn/module_test.go`.

**Interfaces, produced:**

```go
// model
type NamedCheck struct {
	Name  string
	Check Check

	Summary string // one line for the help, "" for none
	Covers  string // what has to be true for it to pass and what it leaves out, for the help, "" for none
}

// module
type Column struct {
	Header string
	Help   string // what its values say, for virga status --help, "" for none
	Value  func(c *model.Cluster, node string) string
}

// Executor is a module whose Observe runs commands in instances of the cluster.
type Executor interface {
	Executes() string // the commands and where they run, after "The module <name> also runs"
}

// cli
func readsOnly(modules []module.Module) string // the paragraph on how the cluster is read
```

- [ ] **Step 1: Write the failing tests** in `cli/help_test.go`:
  - `TestCheckHelpSaysWhatItCovers`: a check with a `Summary` and `Covers` has the summary in its module's list and `Covers` in its own help. A check without has `Run the check <name>` and no empty paragraph, `\n\n\n`.
  - `TestStatusHelpListsTheColumns`: under `Columns:` every header that `nodeTable` prints for the loaded modules has a line, in the table's order, `OWN CERTIFICATE` last. A column without `Help` has its header alone.
  - `TestHelpSaysWhatReadingRuns`: with cluster and incusos alone, `status --help`, `cluster healthy --help` and `model record --help` say `It sends GET requests and nothing else`. With a module that is an `Executor` they don't, and have its text.
- [ ] **Step 2: Run** `go test ./cli -run 'CheckHelp|StatusHelp|ReadingRuns'`. Expected: FAIL, the fields don't exist.
- [ ] **Step 3: Implement**, and fill the seven checks and seven columns from the code of each check. `cluster.healthy` names what it leaves to other modules: replicated storage, the overlay network, the instances.
- [ ] **Step 4: Run** `go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** per package: `model`, `module`, `cluster`, `incusos`, `linstor`, `ovn`, then `cli`.

### Task 2: An update of a virtual cluster (entry 25)

**Files:** Modify `incusos/update.go`. Test `incusos/update_test.go`, `test/system/update/update_test.go`.

- [ ] **Step 1: Write the failing test.** `TestUpdateHelpHasAScenario`: the help has a paragraph `Virtual clusters:` with a scenario that calls `harness.Start`, `c.Offer`, `c.Do(t, incusos.Update.With(incusos.UpdateArgs{}))` and `c.Check`, and the command that runs it, `VIRGA_RELEASE=<installed release> virga test -- -run TestUpdate`. The scenario, put into a file with the starter's package and imports, passes `go vet -tags virga` in a directory `adapter.Init` made, a test of `adapter` that skips without a network.
- [ ] **Step 2: The refusal.** `pinnedHint` is `. A virtual cluster only updates in a test, which offers it a release with c.Offer. virga incusos update --help shows such a test`. The existing tests that name the old text get the new one.
- [ ] **Step 3: Run** `go test ./incusos ./adapter`. Expected: PASS.
- [ ] **Step 4: Commit** `incusos: Say how to test an update on a virtual cluster`.

### Task 3: The install image (entries 15 and 16)

**Files:** Modify `incusos/media.go`. Test `incusos/media_test.go`.

- [ ] **Step 1: Write the failing test.** `TestMediaHelpExampleIsATopology`: the YAML between `Example:` and the next heading in the help, under `nodes:` of a whole topology, parses with `topology.Parse`, and `seed.Real` gives `install.yaml`, `network.yaml`, `services.yaml` from it. The help names each field of `topology.Hardware` by its yaml tag, by reflection, so a new one can't be forgotten.
- [ ] **Step 2: Run** it. Expected: FAIL, no example.
- [ ] **Step 3: Write the text.** The end says: the file has mode 0600, since it may hold a password or a private key. An existing file isn't overwritten. A failed build leaves no file.
- [ ] **Step 4: Run** `go test ./incusos`. Expected: PASS.
- [ ] **Step 5: Commit** `incusos: List a node's install settings in the help of media`.

### Task 4: `virga init` and `virga test` (entries 4, 5, 8, 10, 11 and 30)

**Files:** Modify `cli/adapter.go`, `adapter/init.go`, `adapter/template/main.go.tmpl`, `adapter/template/cluster_test.go.tmpl`, `topology/topology.go`, `examples/*/virga/main.go`. Test `cli/adapter_test.go`, `adapter/init_test.go`.

- [ ] **Step 1: Write the failing tests.**
  - `TestInitHelpListsTheFilesItCreates`: the names listed under `It creates:` are the files `adapter.Init` writes, `go.sum` among them, and no other.
  - `TestNoVirgaDirectory`: `virga test` without one is `Error: this repository has no virga/ directory. Use virga init to create one`, exit code 2.
  - `TestInitFilesExplainThemselves`: `main.go` doesn't have `virga is Virga` and has `go mod tidy`, `topology.yaml` starts with a comment and parses to the same topology as before.
- [ ] **Step 2: Run** `go test ./cli ./adapter`. Expected: FAIL.
- [ ] **Step 3: Write the texts.** The help of init: the files it creates, then what a person may add, then that nothing else has to be installed with a release, and that `--virga` is for people who build Virga themselves. The help of test: nothing has to be prepared, what it builds, what a second run starts from. The error for a section of a module that isn't loaded names `virga/main.go` and `go mod tidy`.
- [ ] **Step 4: Run** `go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `topology`, `adapter`, `examples`, `cli`.

### Task 5: Every other help text (entry 17)

**Files:** Modify `cli/*.go`, `cluster/*.go`, `incusos/*.go`, `tofu/apply.go`, `examples/cluster-ovn/virga/centrals/module.go`. Test `cli/help_test.go`.

- [ ] **Step 1: Write the failing test.** `TestHelpIsPlain` walks the command tree of a binary with every module of Virga and holds the limits above on the description, the summaries and the flags of each command. It leaves out code: indented lines.
- [ ] **Step 2: Run** `go test ./cli -run TestHelpIsPlain`. Expected: FAIL for nearly every command.
- [ ] **Step 3: Rewrite**, then compare each new text with the old one, fact by fact. For each fact that is dropped, look it up in SPEC.md. If SPEC.md lacks it, add it there.
- [ ] **Step 4: Run** `go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** per package: `cluster`, `incusos`, `tofu`, `examples`, `cli` last with the test.

### Task 6: The errors (entry 17)

**Files:** Modify those of `cli`, `adapter`, `env`, `runtime`, `substrate`, `release`, `seed`, `incusos`, `cluster`, `linstor`, `ovn` that have one on the list. Test: theirs.

- [ ] **Step 1: List** every error text of the source and mark those that are compressed, turned around or use a word of the table above without saying what it is.
- [ ] **Step 2: Rewrite** each as what happened, why, and what to do, in that order. Names, ids, paths and commands in it stay. Change the tests that hold the old text first, and see them fail.
- [ ] **Step 3: Run** `go test ./...`, and `git grep` each old text in `docs/`, `test/` and `examples/`. Expected: PASS, no old text left.
- [ ] **Step 4: Commit** per package.

### Task 7: README and SPEC (entries 1 and 11, and what the others changed)

**Files:** Modify `README.md`, `docs/SPEC.md`, `docs/TESTING.md` where they quote a text.

- [ ] **Step 1: README.** Install gets the mise line, `mise use go:hosaka.cc/virga/cmd/virga`, tried in an empty directory with a data directory of its own. A section on modules says which there are, how `main.go` loads one, and that `go mod tidy` in `virga/` follows.
- [ ] **Step 2: SPEC.** Section 9 "Help" gets the rules and the test that holds them, and what a check's and status's help have. Section 5.4 gets the new fields and `Executor`. Each quoted text that changed is updated.
- [ ] **Step 3: Commit** `docs: ...`.

### Task 8: Prove it

- [ ] `just check` and `just test` on the last commit, and `go test` on each commit.
- [ ] `just test system adapter env`, the areas that print these texts and use the starter's files.
- [ ] A reader who hasn't seen Virga, a fresh agent, reads the new help and says which sentences need a second read. Those are fixed.
- [ ] The whole-branch review.
