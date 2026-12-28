# Readable Plans and Runs, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person can read what an operation is about to do, say yes to it knowing what it costs, and follow it while it runs.

**Architecture:** A plan gets sections, notes with items and a summary, which the modules fill in as they plan. The runtime prints them, in color on a terminal, and a record's log keeps the section of each outcome so `virga operation log` prints the same structure. The update reads which LINSTOR satellite the offered release carries, so its plan says what happens to LINSTOR and to the instances at each member's turn.

**Tech Stack:** Go 1.26, cobra, `fatih/color` 1.19.0 (a direct dependency already), the Incus and incus-osd API packages. No new dependency.

**Spec:** `docs/SPEC.md` sections 5.6 (plans, records), 6.2 (update, reboot), 6.3 (what the evacuation does), 6.4 (LINSTOR in the update), 7.4 (what a run prints) and 9 (`operation log`). The feedback is the table below.

## Global Constraints

- `just check` and `just test` pass on every commit, and commits follow `CONTRIBUTING.md`: one per package, `<package>: Change XYZ`.
- Code comments are one line. No semicolons in prose. Nothing Virga prints names a file of its documentation.
- What an operation does stays as it is: the same gates, steps, waits, order and deadlines. Only what is read for the plan and what is said changes.
- `--format json` stays one JSON object per line. Fields are added and none is renamed or dropped.
- The run's log file keeps one plain line per event, each gate included.
- No escape code where stdout isn't a terminal or `NO_COLOR` is set.
- Every incus command names the remote `virga:`. Nothing runs against a real cluster.

## The feedback and where it goes

| Entry | What it asks | Tasks |
|---|---|---|
| 20 | the plan names LINSTOR's versions and that the run will stop for the controller | 1, 5, 7 |
| 21 | what is about to happen first, then steps by node, no notes that take each other back | 2, 3, 5, 6, 7 |
| 28 | a summary right above the question | 2, 3, 5, 6 |
| 31 | the hint on `cluster.evacuate=stop` says what the moves copy | 6, 7 |
| 26 | structure, color, progress, skipped and slow steps stand out | 2, 3, 4 |
| 27 | where the full log of a run is | 4 |

## Decisions this plan makes

- **One layout everywhere, color on a terminal alone.** A pipe, an agent and a person see the same lines. An entry's line keeps its text, `step join node-2: done`, and gains an indentation under its section's heading, so a `grep` still finds it.
- **A heading is `[2/7] node-2`,** the section's place among the plan's, which is how far along the run is. A plan with no titled section prints flat, as `cluster remove` on one member does.
- **Gates that hold fold into one line,** `27 gates ok`. One that waited or was refused has its own line. The log and JSON have every gate.
- **The summary comes first in a printed plan and again right above the question.** Entry 21 asks for the first and entry 28 for the second. JSON has it once.
- **A caution is a summary line that is highlighted,** `caution: ...`: the run will stop, data is wiped or deleted.
- **A step or wait of 10 seconds or more says how long it took,** `step evacuate node-2: done, 4m12s`, and a step that still runs after 10 seconds says `running` once. Below that a duration is noise.
- **A run that printed its plan begins with `operation <id>: started`,** which divides the plan from the run and gives the id while it is needed.
- **The coming LINSTOR version is that of `linstor-satellite` in the manifest of the offered release's `incus-linstor`,** checked against the signed index. When it can't be read the update goes on as today and the plan says it isn't known.
- **How a member evacuates in a roll is asked for its turn,** `incusos.RollEvacuator`, an optional interface beside `Evacuator`. Modules outside this repository keep compiling.
- **The hint isn't a recommendation any more.** The reason is one note, what the setting would copy is another.

## Review Focus

1. The manifest can't be read (offline mirror, no `incus-linstor` in the release): the update is still planned, and says that LINSTOR's version isn't known and what that means. Task 1, 5 and 7.
2. A resume whose earlier run evacuated a member: no caution that the run will stop for the controller, which is upgraded by then. Task 7.
3. `--format json`, a pipe and `NO_COLOR`: no escape codes, no headings or blank lines among the JSON. Task 3.
4. A record that v0.2.0 wrote, and a run whose directory was deleted: `operation log` prints it flat, and says that the full log is gone. Task 4.
5. A member with no instances, or whose instances or pools weren't read: the summary says so and never `0 instances stop`. Task 6.

---

### Task 1: The version of a package in a release's component

**Files:** Create `release/manifest.go`, `release/manifest_test.go`. Modify `release/store.go` (`Package` shares the parsing).

**Produces:** `func (i *Index) ReadPackage(ctx context.Context, client *http.Client, serverURL, version, architecture string, component images.UpdateFileComponent, name string) (string, error)`, which downloads `<serverURL>/<version>/<filename>` of the component's `image-manifest` for the architecture, refuses one whose sha256 isn't the index's, and is the package's Debian version.

- [ ] **Step 1:** `TestReadPackage` serves an index entry and gzipped manifest from `httptest`: `linstor-satellite` in `incus-linstor` for `x86_64` is `1.36.0-1`. Failures, each naming the release: no manifest for the architecture, a wrong sha256, no such package, a 404.
- [ ] **Step 2:** Run `go test ./release -run TestReadPackage`, expect a build failure.
- [ ] **Step 3:** Implement, with `packageIn(data []byte, name string) (version string, found bool, err error)` used by both. Limit the body to 1 MiB.
- [ ] **Step 4:** `go test ./release`, expect ok.
- [ ] **Step 5:** `just check && just test`, commit `release: Read a package's version from a component's manifest`.

### Task 2: Sections, items and a summary in a plan

**Files:** Modify `plan/plan.go`, `plan/plan_test.go`. Create `plan/section.go`.

**Produces:**

```go
type Section struct { Title string; Entries []Entry; Notes []Note }
type Note struct { Text string; Items []string }          // String() is "<text>: <item>, <item>"
type Summary struct { Text string; Caution bool }
func (p *Plan) Section(title string)                       // entries and notes added from here on are in it
func (p *Plan) Note(text string, items ...string)
func (p *Plan) Summary(text string)
func (p *Plan) Caution(text string)
func (p *Plan) Sections() []Section                        // without those that got neither an entry nor a note
func (p *Plan) Summaries() []Summary
```

`Entries()` and `Notes() []string` stay, flat and in the order added.

- [ ] **Step 1:** `TestSections`: a note and step before any `Section`, then two titled sections with one empty between them, give an untitled and two titled ones, and `Entries()` and `Notes()` have all in order. `TestNoteItems`: `"moves 2: a, b"`.
- [ ] **Step 2:** Run, expect a build failure. **Step 3:** Implement. **Step 4:** `go test ./plan`, expect ok.
- [ ] **Step 5:** Commit `plan: Group entries in sections and sum a plan up`.

### Task 3: What a run prints

**Files:** Create `runtime/text.go`, `runtime/text_test.go`. Modify `runtime/run.go`, `operate.go`, `wait.go`, `carry.go`, `record.go`, their tests, `cli/cli.go`.

**Consumes:** Task 2. **Produces:** `Options.Color bool`, `Event.Section`, `Event.Items`, `Event.Seconds`, `Outcome.Section`, and the unexported `style` that Task 4 prints with.

- [ ] **Step 1:** Tests in `runtime/text_test.go`, on a plan with the sections `node-1` and `node-2` and a postcondition:
  - `TestPlanBySection`: a dry run prints the gates' line, the header, the summary, then `[1/3] node-1`, its notes, its entries indented by two spaces, `[2/3] node-2` and `[3/3] postconditions`, each heading after an empty line.
  - `TestSummaryAboveTheQuestion`: on a real target, the header and summary are printed again and nothing after them when `Confirm` is called. With `Yes` they are there once, and in JSON once.
  - `TestGatesFold`: `2 gates ok`, a gate that waited on its own line, a refused one after the fold, all three in the log and in JSON.
  - `TestNoteItemsWrap`: 22 items wrap at 100 columns under their note, and the log has them on one line.
  - `TestColor`: with `Color` a done step has escape codes and without none, and JSON has none with `Color` set.
  - `TestSlowStep`: with the threshold shortened, a step says `running` once and its `done` has the duration, and a quick one neither.
- [ ] **Step 2:** Run, expect failures. **Step 3:** Implement, and bring the existing expectations in `runtime`, `cli` and `cluster` tests to the new lines.
- [ ] **Step 4:** `just check && just test`, commit `runtime: Print plans and runs by section, with a summary and in color`.

### Task 4: `virga operation log`

**Files:** Create `runtime/logtext.go`, `runtime/logtext_test.go`. Modify `cli/records.go`, `cli/records_test.go`, `cli/operation.go` (the help names the log).

**Produces:** `func (s *Records) WriteLog(w io.Writer, id string, colored bool) error`.

Per run: `run <id>`, the folded gates, each section's title and its outcomes as `<time> <kind> <name>: <outcome>[, <message>][, <duration>]`, then `full log: <state>/virga/runs/<run>/log`, or `its full log is gone` when the file is. A step's `started` is dropped once a later line of the run has its outcome. json and yaml keep the document.

- [ ] **Step 1:** Tests: a run of two sections, a step that never ended keeps `started`, two runs with a log each, outcomes without a section print flat, a deleted run directory.
- [ ] **Step 2:** Run, expect failures. **Step 3:** Implement. The help of `operation log`, and that of every operation, says where the full log is.
- [ ] **Step 4:** `just check && just test`, commit `cli: Print an operation's log by section and name the full log`.

### Task 5: The update and the reboot

**Files:** Modify `incusos/offer.go`, `state.go`, `update.go`, `reboot.go` and their tests.

**Consumes:** Tasks 1 and 2. **Produces:**

```go
// in Offer
Satellite       string `json:"satellite,omitempty"`        // LINSTOR's version in the release's incus-linstor, "1.36.0"
SatelliteUnread string `json:"satellite_unread,omitempty"`
func Offered(c *model.Cluster) (Offer, bool)               // what the members' provider offers on their channel

type RollEvacuator interface {
	RollEvacuationMode(c *model.Cluster, member string, later []string) (mode, why string)
}
func PlannedEvacuation(p *plan.Plan, c *model.Cluster, a RebootArgs) (mode, why string)
```

`RebootArgs` gets an unexported `roll []string`, the members from this one on in an update, which `op` passes over.

- [ ] **Step 1:** Tests: an offer has the satellite only when a node that follows it has `incus-linstor`, and the reason when the manifest is unread. The update's sections are `stage <release>`, `before the first reboot`, one per member in order, `after the last reboot`. The summary has `IncusOS goes from <a> to <b> on node-1, node-2` and `reboots one member at a time: node-2, node-1`. `--stage-only` says that no member reboots. `RollEvacuationMode` gets the members after its own, and `EvacuationMode` is asked in `virga incusos reboot`.
- [ ] **Step 2:** Run, expect failures. **Step 3:** Implement. The live question in `evacuate` stays `EvacuationMode`.
- [ ] **Step 4:** `just check && just test`, commit `incusos: Say what an update changes and plan each evacuation for its turn`.

### Task 6: The cluster's operations

**Files:** Modify `cluster/reboot.go`, `bootstrap.go`, `join.go`, `remove.go`, `poweroff.go`, `poweron.go` and their tests.

**Consumes:** `incusos.PlannedEvacuation`, Task 2. **Produces:** `func EvacuationOf(c *model.Cluster, member string) Evacuation`, whose fields `Stopped`, `Fixed`, `Copied`, `Moved`, `Failing`, `Starting`, `Already` are the instances by `<project>/<name>`, and `Unread string`.

- [ ] **Step 1:** Tests: each evacuation note counts its instances and has their names as items. The summary has one line per member, `node-2: 22 instances stop, and are down until it is restored`, `node-1: 1 instance stops, and is down until it is restored, 5 move to another member, 2 of them with a copy of their data`, `node-3: no instance runs on it`, and what is unread. Bootstrap has a section per node. A removal's caution counts what it deletes and a wipe's names the drives.
- [ ] **Step 2:** Run, expect failures. **Step 3:** Implement.
- [ ] **Step 4:** `just check && just test`, commit `cluster: Sum operations up and list instances under their notes`.

### Task 7: LINSTOR in the update's plan

**Files:** Modify `linstor/update.go`, `linstor/reboot.go` and their tests.

**Consumes:** `incusos.Offered`, `incusos.RollEvacuator`, `cluster.EvacuationOf`.

- [ ] **Step 1:** Tests, from a controller at 1.35.3:
  - an offer of 1.36.0: summary `LINSTOR goes from 1.35.3 to 1.36.0`. Without a `ControllerUpgrader` that adds a step the caution `this run stops before the first reboot, since no module here upgrades LINSTOR's controller. Once version 1.36.0 is installed where it runs, virga operation resume goes on`, with one none.
  - every member but the last stops its instances in place and the last goes by `cluster.evacuate`, in notes and summary.
  - an offer of the same version: `LINSTOR stays at 1.35.3`, and the notes go by `cluster.evacuate`.
  - an unread manifest: `whether LINSTOR's version changes isn't known: <why>`, with the note on what that means for the evacuations.
  - a resume that evacuated a member: no caution.
  - the controller's member in a reboot: the note's reason has no recommendation, and a second one names what `cluster.evacuate=stop` on the controller alone would copy to another member and back.
- [ ] **Step 2:** Run, expect failures. **Step 3:** Implement. **Step 4:** `just check && just test`, commit `linstor: Say in the plan what an update does to LINSTOR`.

### Task 8: System tests and the specification

**Files:** Modify `test/suite/command.go` (`HasLine` passes over a line's indentation and duration), the tests under `test/system/` that match printed lines, `docs/SPEC.md` sections 5.6, 6.2, 6.3, 6.4, 7.4 and 9.

- [ ] **Step 1:** `HasLine` with a unit test. It goes in before Task 5, whose sections indent the lines, as `tests: Match a printed line whatever its indentation`.
- [ ] **Step 2:** Update SPEC.md, commit `docs: Specify sections, summaries and what an update says of LINSTOR`.
- [ ] **Step 3:** Proof, with free memory checked first: `just test system cluster -run TestClusterBootstrap` and `just test system update`, which print sections, a detached run and the log.

### Task 9: Review

- [ ] A fresh reviewer reads the whole branch against this plan and the feedback. Findings are fixed in the commit they belong to.
