# A Status for Each Module Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga incusos status`, `virga linstor status` and `virga ovn status` show what each module knows beyond its columns in `virga status`, and a module of a repository gets a status through the same interface.

**Architecture:** A module declares a status through the optional interface `module.StatusOwner`: columns, a function for the lines under the table, and an optional extra read. One function of the package `module` turns a status, a model and the loaded modules into a header, rows and lines. The command line and the test harness both draw from it, so every format is written once. The statuses of incusos and linstor name `incusos.ObserveOffers` as their extra read, which is the read of the images server that only an update makes today.

**Tech Stack:** Go, the Incus client `github.com/lxc/incus/v7` and its table renderer, `cobra`, `just` for checks and tests.

**Spec:** `docs/superpowers/specs/2026-12-29-phase-12-a-running-cluster-design.md`, section "Phase 12c: a status for each module". Every column heading, label and line text that the section quotes is used as it is written there. Where this plan and the section differ, the section holds.

## Global Constraints

- `AGENTS.md` and `CONTRIBUTING.md` hold for every task. One commit for each package where it can be, `<package>: Change XYZ`, `docs:`, `tests:`, `examples:`. Every commit passes `just check && just test` by itself.
- Code comments are one line. A doc comment of an exported name in a package that module authors import is documentation: as long as its reader needs, wrapped at 80 columns with a tab counted as 8, in plain simple English. No comment tells history.
- Documents under `docs/` and the examples' READMEs are plain simple English with no semicolons.
- Test first for every change of behaviour: the failing case, then the code.
- No implementer runs a system test, an example's scenario, an `incus` command or anything with `--cluster`. `just check`, `just test` and `go test` are theirs. The runs on a virtual cluster are in Task 9 and are the controller's.
- Nothing under `test/models/` changes. A test that needs offers sets them on the loaded model.
- `virga status` keeps its output, its help and its requests. `cli/status_test.go` passes unchanged but for new tests.
- The texts of an update's plan stay as they are. `linstor/planned_test.go` and the tests of `incusos.Target` pass unchanged.
- No new dependency. Contributions stay compatible with Apache 2.0.
- A status changes nothing on the cluster. Its extra read sends GET requests alone.
- The names `module.StatusOwner`, `module.Status`, `module.Line`, `module.Report`, `module.ReportOf`, `incusos.ObserveOffers`, `incusos.NextUpdate` and `harness.Status` are this plan's. A task may pick a better one and then says so in its report, so that the later tasks' briefs follow.

## Review Focus

1. **The images server gives no answer.** A person expects the status within the time of one request, exit code 0, `not known, the images server wasn't read` and the reason on the last line. Task 3 pins it on a model whose offer has `Unread`.
2. **A cluster between bootstrap and the setup, and a topology without the linstor section.** The linstor part has no controller and no satellites. A person expects a table of `-` and the line `controller  none, storage.linstor.controller_connection is unset`, and no panic. Task 4 pins both.
3. **A node that wasn't read, and a node of the topology that is no member.** Every column of every status has `-` for it or the value that the spec names, and no line names it as a satellite that reboots. Tasks 3, 4 and 5 each pin a row on `test/models/lost.json` or `installed.json`.
4. **A satellite of another version that reads `OFFLINE` for a moment.** LINSTOR shows `OFFLINE` for up to 10 seconds at a time for such a satellite, `docs/UPSTREAM.md`. `RUNS` is then `-` and the status has no `reboot` line for the node, and it must not claim the controller's version. Task 4 pins it.
5. **A module of a repository with a status and no part in the model, in `json`, `yaml` and `csv`.** A person expects the document with `lines` and no error, and for a status without columns an empty `csv`. Task 2 pins it with a test module.

---

### Task 1: The interface and the report

**Files:**
- Modify: `module/module.go`
- Create: `module/status.go`, `module/status_test.go`

**Interfaces:**
- Produces:

```go
// package module
type StatusOwner interface{ Status() Status }

type Status struct {
	Description string
	Columns     []Column
	Lines       func(c *model.Cluster, loaded []Module) []Line
	Observe     func(ctx context.Context, t *Target, c *model.Cluster) error
}

type Line struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// Report is what a status says of one model.
type Report struct {
	Header []string
	Rows   [][]string
	Lines  []Line
}

func ReportOf(s Status, c *model.Cluster, loaded []Module) Report
func (r Report) Text(label string) []string // the texts of the lines with label, in order
```

- [ ] **Step 1: Write the failing tests** in `module/status_test.go`:
  - `TestReportHasNodeFirst`: a status with the columns `A` and `B` on a model with the nodes `node-2` and `node-1` gives the header `NODE, A, B` and the rows in the order `node-1`, `node-2`, each starting with the node's name.
  - `TestReportWithoutColumnsHasNoTable`: `Header` and `Rows` are nil.
  - `TestReportWithoutLines`: a nil `Lines` gives nil `Lines`.
  - `TestLinesGetTheLoadedModules`: `Lines` receives the slice that `ReportOf` got, in its order.
  - `TestReportText`: with the lines `central a`, `connection x`, `central b`, `Text("central")` is `a, b` and `Text("none")` is empty.
- [ ] **Step 2: Run** `go test ./module -run 'Report|Lines'`. Expected: it doesn't compile.
- [ ] **Step 3: Implement** the types and `ReportOf` in `module/status.go`. `ReportOf` never calls `Observe`. The doc comments say what the spec's section "The interface" says of each field, and the comment of `StatusOwner` shows `var _ module.StatusOwner = Module{}`. Add `[StatusOwner]` to the two lists of optional interfaces in the package comment and in the comment of `Module` in `module/module.go`.
- [ ] **Step 4: Run** `go test ./module`. Expected: PASS.
- [ ] **Step 5: Commit** `module: Add a status that a module declares`.

### Task 2: The command

**Files:**
- Modify: `cli/operation.go` (`moduleCommand`, `contents`), `cli/cli.go` (the condition that gives a module its group), `cli/status.go`
- Create: `cli/modulestatus.go`, `cli/modulestatus_test.go`
- Modify: `cli/help_test.go` for the group's help

**Interfaces:**
- Consumes: Task 1.
- Produces: `virga <module> status` for every loaded `module.StatusOwner`. The document of `json` and `yaml` is `statusDocument` with one more field, `Lines []module.Line` with the tag `json:"lines,omitempty"`, which `virga status` leaves empty.

- [ ] **Step 1: Write the failing tests** in `cli/modulestatus_test.go`, with a test module `probe` that has a status, two checks and no `Observer`, on the fake cluster that `cli/status_test.go` uses:
  - `TestModuleStatusFormats`: `table` has the table, an empty line, the lines with their labels padded to the widest label plus two spaces, an empty line, and `ok    probe.<check>` or `fail  probe.<check>: <reason>` for the module's checks alone. `compact` is the same with the compact table. `csv` has the rows alone. `json` and `yaml` have `model`, `checks` with the results of every module's checks, and `lines`.
  - `TestModuleStatusLeavesEmptyPartsOut`: a status without columns starts with its lines, a status without lines has the table and then the checks with one empty line between, a module without checks ends with its lines, and none of them has two empty lines in a row or one at the end. `csv` of a status without columns prints nothing and exits with 0.
  - `TestModuleStatusRunsItsObserve`: `Observe` is called once, after the observation and before `Lines`, and what it wrote to the model is in the `json` document.
  - `TestModuleStatusExitCodes`: 0 when a check of the module fails, 1 when the cluster can't be read, 1 when `Observe` returns an error, with that error on stderr.
  - `TestModuleStatusHelp`: the help has the status's `Description`, each column with its help as `virga status --help` lists columns, the paragraph of `readsOnly`, and under `Exit codes:` the line `  0  the cluster was read, also when a check under the lines fails` and `  1  the cluster couldn't be read`.
  - `TestModuleStatusTakesNoArgument`: `virga probe status x` is a usage error.
  - `TestAStatusAndACheckOfThatName`: a module with a status and a check `probe.status` makes Virga refuse to start with `the probe module has a status and a check named status, and virga probe status can be only one of them`. The same for an operation and for a local command, with `an operation` and `a local command`.
  - `TestTheGroupNamesItsStatus`: the help of `virga probe` names `a status` among the kinds, and a module whose only command is its status has a group.
- [ ] **Step 2: Run** `go test ./cli -run 'ModuleStatus|AStatusAnd|TheGroupNames'`. Expected: FAIL.
- [ ] **Step 3: Implement** `func (a *app) moduleStatusCommand(m module.Module, s module.Status) *cobra.Command` in `cli/modulestatus.go`. It follows `status` in `cli/status.go`: `a.start`, `r.Observe`, then `s.Observe` with the run's target unless it is nil, `module.ReportOf(s, c, a.modules)`, `render`, and for `table` and `compact` the lines and `checkLines` of the module's own results. The refusal is where Virga builds the module's group, returned as the error that a start with two modules of one name gives today.
- [ ] **Step 4: Run** `go test ./cli`. Expected: PASS, with `cli/status_test.go` unchanged.
- [ ] **Step 5: Commit** `cli: Add virga <module> status`.

### Task 3: The status of incusos

**Files:**
- Modify: `incusos/offer.go`, `incusos/update.go`, `incusos/state.go`, `incusos/module.go`
- Create: `incusos/status.go`, `incusos/status_test.go`, `incusos/testdata/status-three-staged.txt`, `incusos/testdata/status-clustered.txt`

**Interfaces:**
- Consumes: Task 1.
- Produces:

```go
// package incusos
func ObserveOffers(ctx context.Context, t *module.Target, c *model.Cluster) error // observeOffers, exported
func (Module) Status() module.Status

// NextUpdate returns the release that the coming update brings, and the text
// of the line "next update" of the module's status. release is "" when the
// text starts with "none" or "not known".
func NextUpdate(c *model.Cluster) (release, text string)
```

- [ ] **Step 1: Write the failing tests** in `incusos/status_test.go`. A helper `offered(c, release)` sets one offer on the model for the server and channel of its first read member.
  - `TestStatusOnRecordedModels`: the table format of `module.ReportOf(incusos.Module{}.Status(), c, nil)` on `clustered.json` with a newer offer and on `three-staged.json` equals the file under `testdata`. A helper draws the report as Task 2 does without the checks: the table through `incuscli.RenderTable`, an empty line, the padded lines. `go test ./incusos -run TestStatusOnRecordedModels -update` writes the files.
  - `TestStatusColumnsAreThoseOfVirgaStatus`: the headers and the cells equal `StatusColumns()` for every node of `lost.json`.
  - `TestNextUpdate`, a table of cases with the texts of the spec's table for incusos, each on `clustered.json` changed by the test: a newer offer gives `brings IncusOS <offered>`, every member staged it gives `brings IncusOS <release>, which every member staged`, the offer equal to what runs gives `none, every member runs IncusOS <release>, the newest that the images server offers`, an offer with `Release` empty gives `none, the images server has no release on the channel <channel>`, a member ahead gives `none, <member> runs <release>, newer than the offered <offered>`, an offer with `Unread` gives `not known, the images server wasn't read`, and no offers at all, two channels, another provider and no member read each give `not known, ` and a reason that has neither `--stage-only` nor `when the update began` nor `VIRGA_RELEASE` in it.
  - `TestStatusLines`: with one server the labels are `offer`, `next update`, `images server` in that order, the offer is `<release> on the channel <channel>` and the last line is the URL alone. With `Unread` there is no `offer` line and the last line is `<url>, not read: <reason>`. With offers of two servers there are two last lines and each `offer` ends with ` of <url>`. On a model whose members have another provider than `images` there is no `images server` line.
- [ ] **Step 2: Run** `go test ./incusos -run 'Status|NextUpdate'`. Expected: it doesn't compile.
- [ ] **Step 3: Implement.** Rename `observeOffers` to `ObserveOffers` with a doc comment, and keep `Update`'s spec on it. `Status()` has the five columns of `StatusColumns()`, `Observe: ObserveOffers`, and a `Description` that says: the status also asks the images server of the nodes' provider for its index, with one GET request for each server from the machine that runs Virga, through the proxy on a real cluster. The doc comment of `NextUpdate` says how it stands to `Target`: both name the same release, `NextUpdate` adds a text in the words of a status, and the reasons of `Target` keep the advice for a plan. `NextUpdate` takes its cases from the same code as `Target`: split the reason of each case in `Target` from the hints that `Target` appends, so that `Target` returns the texts that it returns today and `NextUpdate` has the reason alone. The signature of `Target` stays.
- [ ] **Step 4: Change the doc comments** of `State.Offers`, `Offered` and `Target` so that they name the statuses of incusos and linstor beside the update as the readers of the offers.
- [ ] **Step 5: Run** `go test ./incusos`. Expected: PASS, with the tests of `Target` unchanged.
- [ ] **Step 6: Commit** `incusos: Add the module's status`.

### Task 4: The status of linstor

**Files:**
- Modify: `linstor/update.go`, `linstor/module.go`
- Create: `linstor/status.go`, `linstor/status_test.go`, `linstor/testdata/status-linstor.txt`

**Interfaces:**
- Consumes: Task 1, and `incusos.ObserveOffers` and `incusos.NextUpdate` of Task 3.
- Produces: `func (Module) Status() module.Status`.

- [ ] **Step 1: Write the failing tests** in `linstor/status_test.go`, on `test/models/linstor.json` loaded with the modules `incusos`, `cluster` and `linstor`, and with an offer that the test sets, `Satellite` included:
  - `TestStatusOnTheRecordedModel`: the drawn report equals `testdata/status-linstor.txt`, with the helper and the `-update` flag of Task 3.
  - `TestRuns`, a table of cases on one node: `ONLINE` gives the controller's version. `VERSION_MISMATCH` with `Staged` other than the controller's gives `Staged`. `VERSION_MISMATCH` with `Staged` equal to the controller's gives `not <version>`. `OFFLINE`, a node that the controller doesn't list, lists that weren't read and a controller without a version each give `-`.
  - `TestColumnsOfANodeWithoutASatellite`: on `lost.json` or a node without `incus-linstor`, `SATELLITE` and `PINNED` are `-`, and `STORAGE` is `-` for a satellite without storage pools.
  - `TestTheHelpOfRuns`: the `Help` of the column `RUNS` ends with `Virga works it out from the controller's version and the controller's connection to the satellite, and doesn't read it from the node`. The `Help` of `PINNED` says that an update lifts the pin to stage the new satellite and sets it again.
  - `TestControllerLine`: `1.35.3, the instance <instance> of the project <project> on <member>` with the recorded values, `<version>, at <connection>` without an instance, `none, storage.linstor.controller_connection is unset`, and `not read: <reason>`.
  - `TestRebootLines`: one line for each node whose `RUNS` differs from its `SATELLITE`, `node-2 runs 1.35.3 and has 1.36.1 on its disk, which its next reboot starts` and `node-2 runs another satellite than the 1.36.1 on its disk, which its next reboot starts`. No line for a node whose `RUNS` is `-`.
  - `TestNextUpdate`, a table of cases with the texts of the spec's table for linstor. The two endings are cases of their own: with `loaded` holding a module `controller` that is a `linstor.ControllerUpgrader` the text is `brings LINSTOR 1.36.1 with IncusOS <release>. The controller is 1.35.3, and the module controller upgrades it`. With two such modules it ends with `, and the modules a and b upgrade it`. With none it ends with `, and no loaded module upgrades it. The update then stops before the first reboot, at its wait "LINSTOR's controller runs the staged version"`. The other cases: `leaves LINSTOR at 1.35.3, which IncusOS <release> has too`, the older version with `An update refuses that`, the controller not read with `The controller wasn't read`, the text of `incusos.NextUpdate` when it names no release, `not known, the LINSTOR version of IncusOS <release> wasn't read: <reason>` and the same without a reason, and `not known, no member staged the satellite of IncusOS <release>, and the members' provider doesn't offer that release`.
  - `TestTheWaitInTheStatusIsThePlans`: the name in the ending equals the constant `afterUpgrade`.
  - `TestStatusWithoutTheSection`: on `clustered.json`, which has no linstor section, `ReportOf` doesn't panic, every column but `NODE` is `-`, and `controller` is `none, storage.linstor.controller_connection is unset`.
- [ ] **Step 2: Run** `go test ./linstor -run 'Status|Runs|Line|NextUpdate|Columns|TheHelp|TheWait'`. Expected: it doesn't compile.
- [ ] **Step 3: Implement** `Status()` in `linstor/status.go` with the columns `SATELLITE`, `PINNED`, `RUNS`, `CONNECTION` and `STORAGE`, `Observe: incusos.ObserveOffers`, and a `Description` that says of the images server what incusos's says. The version in `next update` comes from `comingVersion`. Give `comingVersion` a way to tell its failing cases apart, so that the status has its own words and the plan's sentences stay as `linstor/planned_test.go` holds them. The release in the text is `releaseToStage(c)`. The modules that upgrade the controller are those in `loaded` that are a `ControllerUpgrader`, by `Name()`, in the order of `loaded`.
- [ ] **Step 4: Run** `go test ./linstor`. Expected: PASS, with `planned_test.go` unchanged.
- [ ] **Step 5: Commit** `linstor: Add the module's status`.

### Task 5: The status of ovn

**Files:**
- Modify: `ovn/module.go`
- Create: `ovn/status.go`, `ovn/status_test.go`, `ovn/testdata/status-ovn.txt`

**Interfaces:**
- Consumes: Task 1.
- Produces: `func (Module) Status() module.Status`, with no `Observe`.

- [ ] **Step 1: Write the failing tests** in `ovn/status_test.go`, on `test/models/ovn.json`:
  - `TestStatusOnTheRecordedModel`: the drawn report equals `testdata/status-ovn.txt`.
  - `TestColumns`: `SERVICE` is `on`, `off` or `-` for a node with `Unread`. `TUNNEL` is `<address> <protocol>` or `-`. `CHASSIS` is `yes`, `no`, or `-` when `ChassisUnread` is set.
  - `TestConnectionLine`: the value of the key, `none, network.ovn.northbound_connection is unset`, and the ending `, outside the cluster` when `Outside` is true.
  - `TestCentralLines`: `<address>, the instance <instance> of the project <project> on <member>: northbound leader, southbound follower` for `Leader` `self` and another ID, `no leader` for `unknown`, `not read` for a database with `Unread`, and `<address>: <reason>` for a central with `Unread`.
  - `TestChassisLine`: no line when every chassis has a node's hostname, `OVN lists 2 that belong to no node: host-a, host-b`, and `not read: <reason>`.
  - `TestNetworksLine`: `default/ovn0 Created, default/ovn1 Created`, `none`, and `not read: <reason>`.
  - `TestStatusWithoutOVN`: on `clustered.json` the report doesn't panic and `connection` says that the key is unset.
- [ ] **Step 2: Run** `go test ./ovn -run 'Status|Columns|Line'`. Expected: it doesn't compile.
- [ ] **Step 3: Implement** `Status()` in `ovn/status.go`, with the assertion line in `ovn/module.go`.
- [ ] **Step 4: Run** `go test ./ovn`. Expected: PASS.
- [ ] **Step 5: Commit** `ovn: Add the module's status`.

### Task 6: The harness

**Files:**
- Modify: `harness/harness.go`, `harness/harness_test.go`

**Interfaces:**
- Consumes: Task 1.
- Produces: `func (c *Cluster) Status(t testing.TB, m module.StatusOwner) module.Report`.

- [ ] **Step 1: Write the failing test** `TestStatusObservesAndRunsTheStatusesObserve` beside the tests of `Check`: `Status` observes once, calls the status's `Observe` with the cluster's target, gives `Lines` the modules of the run, and fails the test with `observing the cluster: ...` or `reading what the status needs: ...`.
- [ ] **Step 2: Run** `go test ./harness -run TestStatus`. Expected: it doesn't compile.
- [ ] **Step 3: Implement** `Status` after `Check`, with a doc comment for module authors that shows `c.Offer` before a status that reads the offers.
- [ ] **Step 4: Run** `go test ./harness`. Expected: PASS.
- [ ] **Step 5: Commit** `harness: Read a module's status in a scenario`.

### Task 7: The examples

**Files:**
- Modify: `examples/cluster-linstor/virga/cluster_test.go`, `examples/cluster-linstor/README.md`, `examples/cluster-ovn/virga/cluster_test.go`

**Interfaces:**
- Consumes: `harness.Status` of Task 6, `module.Report.Text` of Task 1.

- [ ] **Step 1: Change `TestUpdateMovesLINSTOR`.** After `c.Offer(t, to)` and before the update, read `c.Status(t, linstor.Module{})`, take `Text("next update")`, and fail unless it has one text that starts with `brings LINSTOR ` or `leaves LINSTOR at `. Keep the version that follows those words. After the update, fail unless `controllerOf(t, c).Version` is that version and the cell `SATELLITE` of every row of a second status is that version. If the text starts with `brings`, the line must also name the example's module with `the module controller upgrades it`.
- [ ] **Step 2: Change `TestAppsReachEachOtherOverOVN`,** or the scenario that the file has for the chassis: read `c.Status(t, ovn.Module{})` once and fail unless the cell `CHASSIS` of every row is `yes`.
- [ ] **Step 3: Add to the README of `examples/cluster-linstor`,** in its part on updates, that `virga linstor status` says before an update which LINSTOR version the update brings and whether the module's `UpgradeController` upgrades the controller. Nothing else in the README changes.
- [ ] **Step 4: Run** `just check` and `go vet ./...` in both examples' `virga` directories. Expected: clean. The scenarios run in Task 9.
- [ ] **Step 5: Commit** `examples: Read the modules' statuses in the scenarios`.

### Task 8: The documents

**Files:**
- Modify: `docs/superpowers/specs/2026-12-29-module-interface-design.md`, `2026-12-29-cli-design.md`, `2026-12-29-module-linstor-design.md`, `2026-12-29-module-incusos-design.md`, `2026-12-29-module-ovn-design.md`, `2026-12-29-harness-design.md`, and `README.md` where it lists the commands that read a cluster

Write each with the `/simple-english` skill.

- [ ] **Step 1:** The module interface gets `StatusOwner` beside the other optional interfaces, with the three points of the spec on `Columns`, `Lines` and `Observe`.
- [ ] **Step 2:** The command line design gets the row `virga <module> status` in its table of commands and the status in the row of `--format`, with what each format has.
- [ ] **Step 3:** Each module's design gets a section "The status" with its columns and lines, and incusos's says that the statuses of incusos and linstor read the offers too.
- [ ] **Step 4:** The harness design gets `Status`.
- [ ] **Step 5: Run** `just check`. Expected: clean.
- [ ] **Step 6: Commit** `docs: Describe the status of each module`.

### Task 9: The proof, and the stage is built

This task is the controller's, and no implementer runs it. Before a heavy run, make sure that the host has the free memory that the run needs.

- [ ] **Step 1: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 2: Run the scenarios of `examples/cluster-ovn`** as `docs/TESTING.md` describes. Expected: PASS, with the status read once.
- [ ] **Step 3: Run `TestUpdateMovesLINSTOR` of `examples/cluster-linstor`** with `UPDATE_FROM` and `VIRGA_RELEASE` set to two releases with different LINSTOR versions, as `docs/TESTING.md` describes. Expected: PASS, and the log has the `next update` text with `brings LINSTOR`.
- [ ] **Step 4: Try the three commands by hand on the environment that Step 3 left,** `virga incusos status`, `virga linstor status` and `virga ovn status`, each in `table` and `json`, and once with the mirror stopped for the `not read` texts. Put what they print in the pull request, with no address of a real cluster in it.
- [ ] **Step 5: Change the documents.** In the phase 12 design, the section of 12c starts with the sentence that the stage is built, as 12b's does. `docs/ROADMAP.md` says that 12a, 12b and 12c are built. If a run found a new fact about upstream, `docs/UPSTREAM.md` gets a row for it.
- [ ] **Step 6: Commit** `docs: Phase 12c is built`.
