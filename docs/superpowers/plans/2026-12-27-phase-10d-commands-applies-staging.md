# Commands, Applies and Staging Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An external command, a tofu apply and a staging each end as they should when something goes wrong around them, and a layer's build runs the commands a scenario binds.

**Architecture:** One small package, `internal/process`, runs a command and tofu alike and is done when the process is. The run carries the scenario's bindings, so builds, keys and the power operations all go by the same ones. Everything that 10c doesn't touch comes first. Three items wait until 10c is merged: the resumed power-on, the names of LINSTOR's pools and the driver of `just example`.

**Tech Stack:** Go 1.26.12, Incus 7.8.0's client, golinstor v0.66.0, OpenTofu. No new dependency.

**Spec:** `docs/SPEC.md` section 14, "Phase 10d: commands, applies and staging", with 5.5 (reads), 5.6 (carried operations), 5.7 (keys), 6.3 (power-off and power-on), 6.4 (the linstor section), 6.6 (applies), 7.1 (commands), 7.3 (staging), 9 (`virga test`) and 10.1 (bindings). The item on LINSTOR's pool names is in 10c's version of section 14.

## Global Constraints

- **Virtual clusters are run by the controller of the plan alone,** from a clone, since a run allows no edits of Go code beside it. The user gave the word after the rebase. Each task is proven by unit tests first.
- Tasks 11 to 13 start once `linstor-update` is merged and this branch is rebased on `main`.
- Code is Apache-2.0 compatible. Nothing is copied from GPL, AGPL or LGPL code.
- `just check` and `just test` pass at every commit. Read `docs/TESTING.md` before writing or running a test, and `CONTRIBUTING.md` for the commit subjects: `<package>:`, `<module>:`, `tests:`, `tools:`, `docs:`. A commit covers one package where it can.
- Commit trailer: `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`.
- A code comment has one line and says what is, never what was. Docs use commas and full stops, no semicolons.
- `docs/SPEC.md` changes with the task that changes the behaviour, in a `docs:` commit of its own. Each task's last step names the sections. A sentence there that points to phase 10d goes once its item is done.
- The engine imports no module. Its tests may.
- Every incus command names its remote, `virga:` for test machines.
- Never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. Real output stays out of the repo.
- Only the user makes a release. No tag is created, moved, deleted or pushed.
- The user's own infrastructure repository is never read.
- The branch is `worktree-commands-applies-staging`, from `main` at `720af1b`.

## Review Focus

Each has a test in the task named, and section 14 names none of them.

1. **A carried power-off of a cluster whose instances couldn't be read.** No gate refuses it, so the step that notes the apps would replace a good list with an empty one. The older list stays. Task 4, `TestACarriedPowerOffWithInstancesUnreadKeepsTheOlderList`.
2. **A second Ctrl-C while tofu ends after the first.** It ends nothing, and tofu's state is still kept. Task 7, `TestASecondInterruptLeavesTofuItsTime`.
3. **A child left behind that never stops writing.** The run ends with the command all the same, and the output it gives is bounded. Task 2, `TestRunEndsUnderAChildThatGoesOnWriting`.
4. **A state over the allowance whose file was cleaned away,** as `$XDG_STATE_HOME` may be. The next apply refuses before tofu runs, in place of starting from no state. Task 8, `TestApplyWhoseStateFileIsGone`.
5. **A binding to a script that isn't there.** `harness.Start` fails before a machine starts, and names the operation and the file. Task 6, `TestKeyOfAMissingBoundCommand`.

## What was tried

| Question | Answer |
|---|---|
| Does `go test` wait for a test binary that takes its time after a SIGINT to the group? | Yes. A test that ended 4 seconds after the signal had its output printed, and `go test` ended with it. |
| Does git open an ignored file or directory when it lists? | No. inotify saw no open of either during `git ls-files --cached --others --exclude-standard`, and saw both once they were read. The same watch works as root, where a mode of 0 proves nothing. |
| Which map keys break `seam.Values`? | Only `for`, in a map and in a map inside a list. `if`, `in`, `null`, `true`, `for_each`, `a.b`, an empty key, `${x}` and `%{if}` all read back as they were. |

## Decisions this plan makes

1. **The bindings hold for every operation the harness runs itself,** the power operations included: a layer's build, `harness.Start`'s own power-on, `PowerCycle` and `Snapshot`. `ByHand` is left out there. Nobody waits at a layer's build, so such an operation goes by its spec.
2. **A key takes the bindings of the operations its build runs,** which are the layer's intents, poweroff and poweron. The CLI knows no binding, so it lists a layer built through one as stale, and its prune takes it. The reason it gives names the command. The two built it with different code, so one key for both would be wrong. The price is that such a scenario and the CLI share no such layer. On one environment each builds its own the first time and restores that one from then on, since a build deletes no older key of a declared layer, only `SnapshotLayer` one of a named layer. The CLI's prune deletes the scenario's. Section 12 says so.
3. **The command of a power operation's own spec is in the key too.** Today only the intents' commands are.
4. **What a command left behind gets SIGTERM when the run is interrupted, until the operation has ended,** its postconditions included. It gets no SIGKILL, and nothing at all when the run ends by itself, since a script may mean to leave a process.
5. **A carried operation that nothing checked fails with exit code 1.** It isn't a refusal, since the command or the person has acted by then. `op.New` still takes a `Command` without `Posts`.
6. **A marked step runs before the command, and a command that then refuses leaves what it kept.** That changes nothing for a later power-on, since the entry of an app that runs doesn't count.
7. **`virga test` gives an interrupted run 45 seconds in place of 10.** tofu alone gets 30 to save its state, and a kill before that would lose what this phase is to keep.
8. **During a harness call signals are held until the call has ended,** as `Ensure` does today while it looks for the Secure Boot setting. Outside a call the test binary ends at once, as now. Ctrl-\ still ends it at any time.
9. **A second step of one name gets a number,** `tofu apply -target=a (2)`, by its order in the plan. A resume plans in the same order, so it finds its record.
10. **What tofu keeps gets a third field, `file`,** the file that holds a state over the allowance. `in_flight` goes back to meaning one thing, an apply that never kept its state. A document without the field reads as before.
11. **A module that stages without `seam.User` is refused by the names of the operation's modules,** when none of them has it. A step doesn't know which module added it. When one of them has it the repository's files are in the key, so nothing misleads.
12. **A host that let one request run out of time isn't asked again in that observation.** Only one that answered nothing before counts, so a slow node isn't given up on halfway. The next observation asks anew.
13. **Only a route through another member gets a share of the time.** The node's own address keeps all of it, since a direct read that took 23 seconds was seen during an update.
14. **What else proves the phase:** all system areas and both examples, since the engine changes, and two checks by hand on `cluster-basic`. All of it waits for the user's word, Task 14.

## Files

| File | What changes |
|---|---|
| `internal/process/process.go` (new) | Runs a process in its own group, gives its output by lines, and says what it left behind. `runtime` and `tofu` use it |
| `runtime/carry.go` | The command goes through `internal/process`. The checks on what a command or a person did |
| `runtime/signals.go` | `Interruptible`, from `findSecureBoot` and `passOn` of `runtime/layers.go` |
| `runtime/workspace.go`, `runtime/client.go` | Staging, its words, its deadline and its cleanup |
| `runtime/run.go`, `runtime/operate.go`, `runtime/power.go`, `runtime/layers.go` | The run's bindings and the definition that runs |
| `plan/plan.go`, `cluster/poweroff.go` | The mark on a step that only keeps a fact |
| `op/op.go`, `seam/workspace.go`, `layer/key.go` | One way to say which modules an operation is made of and which of them stage. The bound commands in a key |
| `harness/` | Hands the bindings and the adapter's directory to the run, and holds signals |
| `adapter/test.go`, `cli/adapter.go`, `test/example/interrupt.go` | The longer grace |
| `tofu/apply.go` | Two applies of one name, which state an apply starts from, `internal/process` |
| `seam/list.go`, `seam/values.go`, `seam/copydir.go` | The three inputs that break them |
| `module/target.go`, `module/observe.go`, `module/silent.go` (new), `incusos/client.go` | A node that never answers, a member that hangs |
| `cluster/poweron.go`, `linstor/`, `test/example/`, `justfile` | The three items after 10c |

---

### Task 1: `seam` holds on the inputs that break it

**Files:**
- Modify: `seam/list.go` (`gitEnv`), `seam/values.go`, `seam/copydir.go` (`checkCopyDir`)
- Test: `seam/list_test.go`, `seam/values_test.go`, `seam/stage_test.go`, `seam/opened_linux_test.go` (new)

**Interfaces:**
- Produces: nothing new. `List`, `Values` and `Manifest.Stage` keep their signatures.

- [ ] **Step 1: Write the failing tests**
  - `TestListUnderGitTrace`: with `GIT_TRACE=1`, then `GIT_TRACE_SETUP=1`, then `GIT_TRACE2=1` set, `List` of a checkout gives the entries it gives without.
  - `TestValuesTakeAKeyNamedFor`: `Values({"v": {"for": 1, "a": 2}})` and `Values({"v": [{"for": 1}]})` parse with `hclparse` and evaluate to the same values. A value without such a key gives the bytes it gives today, held by the existing tests.
  - `TestStageRefusesACopyThatIsACheckout`: a copy directory with a `.git` directory, and one with a `.git` file as a worktree has, are refused with `the staged copy <dir> has a .git, so it is a checkout and staging would empty it`. Every file in it is still there. The case that matters is the swap: `repo` is an earlier copy inside another checkout, `dir` the repository.
- [ ] **Step 2: Run them.** `go test ./seam -run 'GitTrace|KeyNamedFor|IsACheckout' -v`, expected: FAIL, the first with `git warned while listing`, the second with `Invalid 'for' expression`, the third with the files gone.
- [ ] **Step 3: Implement.** `gitEnv` drops every variable whose name starts with `GIT_TRACE`, beside `localEnvVars`. `Values` writes the key `for` of a nested map in quotes, by editing the tokens `hclwrite.TokensForValue` gives, and nothing else of the output. `checkCopyDir` refuses with `os.Lstat(<dir>/.git)` before it looks at the repository.
- [ ] **Step 4: Run them.** Expected: PASS, and `go test ./seam` with them.
- [ ] **Step 5: Close the gaps in seam's own tests.** These pass from the start, so show that each can fail by breaking the code once by hand.
  - `opened_linux_test.go` has `func opened(t *testing.T, paths ...string) func() []string`, an inotify watch of `IN_OPEN` on each path that gives those opened since. The same file has a test for each of those in `list_test.go` and `stage_test.go` that set mode 0, with the watch in place of the mode, so they hold as root. The ones with the mode stay, for the systems without inotify. To see one fail, read the file in the test.
  - `TestStageUnderASwap`: while a goroutine swaps `infra/a.tf` between a file with `mine` and a link to a file outside the repository with `secret`, by rename, 200 stagings run. Each either fails or leaves a copy whose `infra/a.tf` holds `mine`. None holds `secret`. To see it fail, have the copy opened by path in place of through the root.
- [ ] **Step 6: Run** `just check` and `go test ./seam -count=20 -run 'Swap|Ignored'`. Expected: PASS.
- [ ] **Step 7: Commit** `seam: List under GIT_TRACE`, `seam: Quote a map's key for`, `seam: Refuse a copy that is a checkout`, `seam: Test that nothing opens an ignored file, as root too`, and `docs:` for section 7.3.

---

### Task 2: A process ends with its exit

**Files:**
- Create: `internal/process/process.go`, `internal/process/process_test.go`
- Modify: `runtime/carry.go` (`Command.run`, `Command.carry`, `operation.carried`), `runtime/run.go` (drop `lineWriter` when nothing uses it), `tofu/apply.go` (`run`, drop its `lineWriter`), `runtime/export_test.go`
- Test: `runtime/carry_test.go`

**Interfaces:**
- Produces, in package `process`:

```go
// Options is how Run takes a process's output and ends it.
type Options struct {
	Stdout, Stderr func(line string)         // each line without its newline, each called from one goroutine
	Interrupt      func(cmd *exec.Cmd) error // tells the process to end once ctx ends
	Grace          time.Duration             // how long it may then take before it is killed
}

// Run starts cmd in a process group of its own and waits until it exits, however long a child it left holds its output. It is cmd's error.
func Run(ctx context.Context, cmd *exec.Cmd, o Options) error

// Left is what cmd left running in its group, false when nothing is.
func Left(cmd *exec.Cmd) (Group, bool)

// Group is a process group.
type Group int

func (g Group) Alive() bool
func (g Group) End() error // SIGTERM

// Tail is the last lines it was given.
type Tail struct{ /* n, lines */ }

func NewTail(n int) *Tail
func (t *Tail) Add(line string)
func (t *Tail) Lines() []string
```

- Produces, in `runtime`: `var commandGrace` with `SetCommandGrace(t, d)` in `export_test.go`.

- [ ] **Step 1: Write the failing tests of `process`,** each with a `/bin/sh` script and nothing taking over 5 seconds.
  - `TestRunGivesEveryLine`: 5000 numbered lines on stdout, the last without a newline, all given in order.
  - `TestRunDoesNotWaitForAChild`: `echo before; sleep 60 & exit 0` ends within 5 seconds with a nil error and the line `before`, and `Left` gives a group that is `Alive`. After `End` it isn't, within 5 seconds.
  - `TestRunEndsUnderAChildThatGoesOnWriting`: `yes & exit 0` ends within 5 seconds.
  - `TestRunKillsWhatIgnoresTheInterrupt`: `trap '' TERM` and a loop, Grace 200 ms, ctx cancelled once the first line came. It ends within 5 seconds, killed.
  - `TestLeftOfNothing`: a script without a child leaves nothing.
- [ ] **Step 2: Run** `go test ./internal/process`. Expected: FAIL to build.
- [ ] **Step 3: Implement.** `cmd.Stdout` and `cmd.Stderr` are the write ends of two `os.Pipe`, closed in this process after `Start`, so `cmd.Wait` returns at the exit. What was written before it must all be given, and a deadline on a pipe hides what is still in it. So, for each pipe:

```go
_ = r.SetReadDeadline(time.Now()) // ends the reading goroutine
<-ended
_ = r.SetReadDeadline(time.Time{})
drain(r, lines) // syscall.Read through SyscallConn until EAGAIN, EOF or 1 MiB, never waiting
lines.flush()
```

  `drain`'s callback always returns true, so the poller never parks it. 1 MiB is the most a pipe holds for an ordinary user.
- [ ] **Step 4: Run** `go test ./internal/process -race -count=20`. Expected: PASS.
- [ ] **Step 5: Write the failing tests of `runtime`** in `carry_test.go`, with `carryScript`, `until` and `gone`.
  - `TestCommandThatLeavesAChildIsDone`: the script starts `sleep 60 &` and exits 0. The run ends within 5 seconds, prints `done`, and its postcondition was checked. The child still runs, and the test ends it.
  - `TestInterruptEndsWhatACommandLeft`: the same script with a postcondition that never holds. Once the log says the command ended, the context is cancelled. The child is gone within 5 seconds.
  - `TestCommandThatIgnoresSIGTERMIsKilled`: with `SetCommandGrace(t, 200*time.Millisecond)`, a script that traps TERM is gone within 5 seconds of the cancel, and the configuration directory with it.
- [ ] **Step 6: Run them,** with `commandGrace` a var and its setter in place. Expected: the first fails with `exec: WaitDelay expired before I/O complete` and the second leaves the child. The third passes, since it pins what is there already.
- [ ] **Step 7: Implement.** `Command.run` goes through `process.Run`, with SIGTERM to the group as `Interrupt`. When `process.Left` gives a group, the run looks at it every second until it is empty, and ends it once ctx ends. `operation.carried` stops that as it returns, after the postconditions. `tofu`'s `run` goes through `process.Run` too, with `os.Interrupt` to tofu alone and its 30 seconds. Both use `process.Tail`.
- [ ] **Step 8: Run** `go test ./runtime ./tofu -race`. Expected: PASS, the existing tests of both unchanged.
- [ ] **Step 9: Commit** `internal/process: Run a process until it exits`, `runtime: End a command with its exit`, `tofu: Run tofu as runtime runs a command`, and `docs:` for section 5.1 (a row for `internal/process`), 7.1 (the paragraph on a process left behind) and 13.

---

### Task 3: How a carried operation ends

**Files:**
- Modify: `runtime/carry.go` (`Command.carry`, `Command.ended`, `ByHand.continued`, `operation.carried`), `runtime/client.go` (`ClientEnv`, `removeClientConfig`), `runtime/export_test.go`
- Test: `runtime/carry_test.go`, `runtime/client_test.go`, `cluster/join_test.go`

**Interfaces:**
- Consumes: Task 2's `Command.run`.
- Produces: `SetRemoveAll(t, func(string) error)` in `runtime/export_test.go`, over `var removeAll = os.RemoveAll`. A mode can't keep root from removing a directory, so a test sets it.

- [ ] **Step 1: Write the failing tests**
  - `TestCommandRefusesWithABlankLastLine`: stderr `the disk is full\n\n  \n` and exit 2 give the reason `the disk is full`. Blank lines alone give `it gave no reason on stderr`.
  - `TestARefusalWhoseConfigurationStaysIsAFailure`: exit 2 with a `removeAll` that fails. The error isn't `runtime.ErrRefused`, and says both the command's reason and which directory is left.
  - `TestByHandGoesOnAfterAFailedRead`: a `pauser` whose `Continued` fails twice with `connection refused` and then says true. The operation is done, and the failure was printed once, `reading whether virga env continue ran: connection refused. Trying again`.
  - `TestByHandEndsWithItsContext`: a `Continued` that always fails, and a context that ends. The error is the context's.
  - `TestCarriedWithoutAPostconditionIsNotDone`: a `Command` without `Posts`, and `ByHand` with a plan that has none. Each fails, not as `ErrRefused`, with `member.set-role: nothing was checked, since its plan has no postcondition. Whether it is done isn't known`, by the operation's own name. No line `operation … done` is printed.
  - `TestACarriedJoinOfAnUnknownNodeIsNotDone` in `cluster/join_test.go`: `cluster.Join` of `node-9` on a recorded model, carried by `true`.
  - `TestClientEnvLeavesTheCallersProject`: with `INCUS_PROJECT=mine` set, `ClientEnv` has no `INCUS_PROJECT`.
- [ ] **Step 2: Run them.** `go test ./runtime ./cluster -run 'Blank|Stays|ByHand|Postcondition|UnknownNode|Project' -v`, expected: FAIL.
- [ ] **Step 3: Implement.** `carried` checks for postconditions after the carrier has returned nil. `continued` keeps the last failure's text and prints one that differs from it.
- [ ] **Step 4: Run** `go test ./runtime ./cluster ./cli`. Expected: PASS. A test that carries an operation without a postcondition and wants it done gets one.
- [ ] **Step 5: Commit** `runtime: Say what ended a carried operation` and one commit each where the change stands alone (`runtime: Read again whether a person continued`, `runtime: Give a command no INCUS_PROJECT`), and `docs:` for sections 5.6, 6.1 and 7.1.

---

### Task 4: A carried power-off keeps the list

**Files:**
- Modify: `plan/plan.go` (`Step`, `Validate`), `runtime/operate.go`, `runtime/carry.go` (`carried`, `runbook`), `cluster/poweroff.go` (`noteStep` and where it is planned)
- Test: `plan/plan_test.go`, `runtime/carry_test.go`, `runtime/poweron_test.go`, `cluster/poweroff_test.go`

**Interfaces:**
- Produces: `plan.Step.Keeps bool // it only keeps a fact, so a run whose steps a command or a person carries out runs it first`

- [ ] **Step 1: Write the failing tests**
  - `TestValidateRefusesAKeepingStepWithADone` in `plan`: `step note keeps a fact and has a Done, which only a step that changes something has`.
  - `TestCarriedRunsTheStepsThatKeep`: a plan with a marked step, a step, a wait and a postcondition that holds. With a `Command` the marked step has run when the script starts, and the others never do. The dry run lists the marked step before `command <path>`. With `ByHand` the runbook leaves it out and numbers from 1.
  - `TestCarriedStopsAtAStepThatCannotKeep`: the marked step fails. The command never starts, and the run fails.
  - `TestACarriedPowerOffKeepsTheAppsThatRan` in `runtime/poweron_test.go`, beside `TestAResumedPowerOnStartsWhatIsLeft` and on the same kind of fake: a script carries out `cluster.PowerOff` with the app `x` running, then the plan's `cluster.PowerOn` starts `x`.
  - `TestACarriedPowerOffWithInstancesUnreadKeepsTheOlderList` in `cluster/poweroff_test.go`: a model with `State.Unread` set and a kept list of `y`. The plan has no marked step.
- [ ] **Step 2: Run them,** with the field in place and nothing that reads it. Expected: FAIL, the fourth with `no list of apps a power-off stopped is kept`.
- [ ] **Step 3: Implement.** `noteStep` gets the mark, and is planned only when `instancesRead(c)` holds, which a gate asks of a plan's own run anyway. `carried` runs the marked steps by the same code that runs a plan's step, with the operation's `plan.Action`, and writes no record.
- [ ] **Step 4: Run** `go test ./plan ./runtime ./cluster ./linstor ./harness`. Expected: PASS.
- [ ] **Step 5: Commit** `plan: Mark a step that only keeps a fact`, `runtime: Run what keeps a fact before a command`, `cluster: Keep the apps of a carried power-off`, and `docs:` for sections 5.5, 5.6 and 6.3.

---

### Task 5: A staging fails with the right words and leaves nothing

**Files:**
- Modify: `op/op.go`, `seam/workspace.go`, `layer/key.go` (`builders`, `usesStagedCopy`), `runtime/workspace.go`, `runtime/operate.go` (`Operate`), `runtime/run.go`, `runtime/layers.go` (`Layers`, `LayerStates`, `judge`), `cli/snapshot.go`
- Test: `op/op_test.go`, `runtime/workspace_test.go`, `runtime/layers_test.go`

**Interfaces:**
- Produces:

```go
// op: Working are the modules d's run is made of, its owner and those that take part, in module order.
func Working(modules []module.Module, d Definition) []module.Module

// seam: IsUser reports whether v is a User.
func IsUser(v any) bool

// runtime: the context is that of whoever asks for a key, so an interrupt of that call ends the listing.
func Staged(m *seam.Manifest, dir string) func(ctx context.Context) ([]layer.Input, []string, error)
func LayerStates(ctx context.Context, e *env.Env, modules []module.Module, dir string, l Layers) ([]LayerState, error)
```

  and in `Run` a field `running op.Definition`, set by `Operate` for as long as it runs and nil otherwise.

- [ ] **Step 1: Write the failing tests**
  - `TestWorking`: the owner alone, the owner among those that take part once, one that takes part through another, all in module order.
  - `TestWorkspaceWithoutFacts`: a run on an environment without `Options.Facts` fails with `this run has no facts of environment lab, so its workspace can't be staged`. On a real cluster the text stays as it is.
  - `TestStagedEndsWithItsContext`: a `git` on `PATH` that sleeps, and a context cancelled meanwhile. The error is `context.Canceled` and not an `unstageable`, so no layer is called stale for it.
  - `TestStagedGivesUpOnAGitThatHangs`: with the deadline set to 200 ms, the error says `listing <repo> with git took over 200ms` and is an `unstageable`.
  - `TestAPanicInWriteLeavesNoConfiguration`: an environment file whose `Write` panics. The test recovers it, and the client configuration's directory is gone.
  - `TestWorkspaceOfAnOperationWithoutAUser`: an operation of `owner` in which `helper` takes part calls `a.Workspace`, and neither is a `seam.User`. It fails with `owner.run works on the staged copy, and none of its modules owner and helper says so. The one that calls Workspace needs the method StagedCopy`, and the run's directory has no `workspace`.
  - `TestALayersBuildHoldsWhatItStagesToItsKey`, extended: the error ends with `Run virga test again, or virga env rebuild platform`.
- [ ] **Step 2: Run them.** `go test ./op ./runtime -run 'Working|Workspace|Staged|Panic|HoldsWhat' -v`, expected: FAIL.
- [ ] **Step 3: Implement.** `listDeadline`, 30 seconds and a var that a test sets, bounds the listing in `Repository`, so in a staging as in a key. `Staged` looks at ctx between two files. `stage` closes what it opened in a defer unless it returned a workspace. `layer/key.go` and `runtime/workspace.go` use `op.Working` and `seam.IsUser`, and both `usesStagedCopy` go. `Layers.Staged` has the type `Staged` gives. Each method of `Run` that asks for a key, and `judge`, bind their own context to it as they make a `layer.Data`, whose `Staged` stays as it is. A context bound in `Staged` itself would be the one of `harness.Start`, which is over by the time `Snapshot` asks.
- [ ] **Step 4: Run** `go test ./op ./seam ./layer ./runtime ./cli ./harness`. Expected: PASS.
- [ ] **Step 5: Commit** `op: Name the modules an operation is made of`, `runtime: Bound the listing for a key`, `runtime: Say why a workspace can't be staged`, and `docs:` for sections 5.7 and 7.3.

---

### Task 6: A layer's build goes through the bindings

**Files:**
- Modify: `runtime/run.go` (`Options`, `Run`), `runtime/carry.go` (`Command`), `runtime/power.go` (`request`, `powerOn`), `runtime/layers.go` (`Layers`, `judge`, each `layer.Data`), `layer/key.go` (`Data`, `data`), `harness/harness.go` (`Start`, `Cluster`), `harness/bind.go` (`carrierOf`), `harness/placement.go`
- Test: `layer/key_test.go`, `runtime/power_test.go`, `runtime/layers_test.go`, `harness/bind_test.go`, `harness/placement_test.go`

**Interfaces:**
- Consumes: `op.Working` of Task 5.
- Produces:

```go
// runtime
type Command struct {
	Path string
	Dir  string // where a relative Path is from, "" for the run's Options.Dir
}
// Options gains
Bound map[op.Definition]Command // carries out these operations wherever the run starts them itself, a layer's build included

func (r *Run) Placement() []seam.Edit

// layer.Data gains
Bound map[op.Definition]string // the file of the command bound to an operation

// harness: what Start gives runtime.Start, without a host
func options(s virga.Setup, bind Bindings, out io.Writer) (runtime.Options, error)
```

- [ ] **Step 1: Write the failing tests of the key**
  - `TestKeyTakesABoundCommand`: a layer built by `cluster.bootstrap`, with a command bound to it, then to `poweron`. Each gives an input `the command bound to cluster.bootstrap`, by the operation's name, and an edit of the file changes the key. A binding of `cluster.join`, which the build doesn't run, changes nothing. Without a binding the inputs are the ones of today, so no layer is rebuilt for this phase alone.
  - `TestKeyTakesAPowerOperationsOwnCommand`: a power module whose poweron has a `Command` gives an input `command <path>`. Bound to another command it has that one's input alone, since its own never runs.
  - `TestKeyOfAMissingBoundCommand`: fails with `the command bound to cluster.poweroff: open <path>: no such file or directory`.
- [ ] **Step 2: Write the failing tests of the run**
  - `TestABuildRunsTheBoundCommands`: `StopEnv` and `StartEnv` of a run with `Bound` for both power operations run the scripts, and no step of either plan but the marked one of Task 4.
  - `TestAPowerOnByACommandWaitsForThePeers`: a `poweron` carried by a command, on two fake members of which one answers `GET /1.0?target=<other>` with an error twice. `StartEnv` prints `wait every member reaches the others: done` after the command's `done`, and node-1 was asked three times. With the module's own plan the wait is the plan's, printed once.
- [ ] **Step 3: Write the failing tests of the harness**
  - `TestOptionsHaveTheBindings`: `Command("testdata/off.sh")` bound to `cluster.PowerOff` becomes a `runtime.Command` with `Dir` the test's package. `ByHand` isn't in `Bound`.
  - `TestAScenarioInASubpackageHasTheBinarysKey`: a repository whose `virga/scripts/boot.sh` a spec names as `scripts/boot.sh`. From `virga/deep/`, which has another `scripts/boot.sh`, `options` gives a `Dir` for which `layer.Wanted` gives the key it gives in `virga/`.
  - `TestPlacementFailsAtTheCall` asks `c.run.Placement()` in place of `c.placement`.
- [ ] **Step 4: Run them.** Expected: FAIL to build.
- [ ] **Step 5: Implement.** `options` finds the adapter's directory with `seam.Locate("")`. `carrierOf` gives each `harness.Command` the test's working directory as `Dir`. `Run.request` sets `By` from `Bound`. `Layers` gets an unexported `bound`, which every `Run` method that takes `Layers` fills from the run, so `judge` and both `layer.Wanted` calls see the same one, and the CLI's have none. `powerOn` waits for `plan.PeersWait()` once a carrier has carried the operation out. `Cluster.placement` goes.
- [ ] **Step 6: Run** `go test ./layer ./runtime ./harness ./cli`. Expected: PASS.
- [ ] **Step 7: Commit** `layer: Take a bound command into the key`, `runtime: Build a layer through the run's bindings`, `harness: Hand the bindings to the run`, `harness: Resolve an operation's own command as the binary does`, and `docs:` for sections 5.7 (the exception for a relative command goes, decision 2 comes), 5.8, 10.1 (the bindings hold for a build, `ByHand` doesn't) and 12. Section 12 gets a limitation of its own: a scenario that binds a command to an operation of a layer's build, and the CLI, find each other's layers stale on the same environment. So each builds its own the first time and restores that one from then on, and `virga env snapshot prune` deletes the ones the scenario built. An environment for each, by `VIRGA_ENV`, keeps both.

---

### Task 7: An interrupt of a scenario

**Files:**
- Modify: `runtime/signals.go`, `runtime/layers.go` (`findSecureBoot`, `passOn` go), `harness/harness.go`, `harness/bind.go`, `adapter/test.go`, `adapter/export_test.go` (new, `SetTestGrace`), `cli/adapter.go`, `test/example/interrupt.go`, `tofu/testdata/tofu` (a setting `FAKE_TOFU_LINGER`, the seconds its trap takes)
- Test: `runtime/firmware_test.go`, `harness/interrupt_test.go` (new), `adapter/adapter_test.go`

**Interfaces:**
- Consumes: Task 2's ends of a command and of tofu.
- Produces:

```go
// runtime: Interruptible is f's error, with a context that ends at the first of Interrupts. It holds every one of them until f returns. A process that handles none of them itself then ends by the one it got, without its cleanups.
func Interruptible(ctx context.Context, f func(ctx context.Context) error) error
```

- [ ] **Step 1: Write the failing tests**
  - `TestFindSecureBoot…` of `firmware_test.go` become tests of `Interruptible`, with the same asserts. One more: a second signal while `f` still runs ends nothing.
  - `harness/interrupt_test.go` starts the test binary again, as `TestFindSecureBootEndsAProcessWithoutAHandler` does, and sends it SIGTERM, since a shell has its background jobs ignore SIGINT. It uses the fakes of `fault_test.go`.
    - `TestInterruptOfAScenarioEndsItsCommand`: the scenario is in `c.Do` with a script that writes `ended` on TERM and would otherwise sleep for a minute. The binary ends by the signal within 5 seconds, `ended` is there, and the client configuration is gone.
    - `TestInterruptOfAScenarioKeepsTofusState`: `c.Do(tofu.Apply…)` with `tofu/testdata/tofu` as the `tofu` on `PATH` and `FAKE_TOFU_HANG` set, and a `runtime.FileKeeper` as the target's keeper. The binary ends by the signal, and the kept document has a `state` and no `in_flight`.
    - `TestASecondInterruptLeavesTofuItsTime`: the same with `FAKE_TOFU_LINGER=1` and a second signal 200 ms after the first. The document has its `state`.
  - `TestTestInterrupted` in `adapter`: a scenario that takes 2 seconds to end after the signal has printed its last line. With `SetTestGrace(t, 500*time.Millisecond)` it is killed.
- [ ] **Step 2: Run them.** Expected: the harness's tests fail, with the script and the fake tofu still running. The tests end both.
- [ ] **Step 3: Implement.** `Interruptible` is `findSecureBoot` for any `f`, and `Ensure` uses it where it called that. In the harness it goes around each `run` call of `Start`, `Do`, `Refused`, `Fails`, `Resume`, `PowerCycle` and `Snapshot`, with `c.fail` outside of it, since a `Fatal` inside would skip its end. `testGrace` becomes a var of 45 seconds, over the 30 that tofu gets. `virga test`'s help says 45, and `interruptGrace` in `test/example/interrupt.go` becomes 60 seconds with its comment.
- [ ] **Step 4: Run** `go test ./runtime ./harness ./adapter ./cli ./test/example -race`. Expected: PASS.
- [ ] **Step 5: Commit** `runtime: Hold a signal for any work it ends`, `harness: End what a scenario runs on an interrupt`, `adapter: Give an interrupted test the time tofu takes`, `cli: …` for the help, `tests: …` for the driver, and `docs:` for sections 6.6, 7.1, 9 and 13.

---

### Task 8: Applies

**Files:**
- Modify: `tofu/apply.go` (`Kept`, `Entries`, `startingState`, `markInFlight`, `keepState`, `keepWithoutState`)
- Test: `tofu/apply_test.go`

**Interfaces:**
- Produces: `Kept.File string` with the tag `json:"file,omitempty"`, the file that holds the state when it is over the allowance.

What an apply starts from, and what it says. The caveat is the line its error ends with when it then fails.

| The document | Starts from | Says | Caveat |
|---|---|---|---|
| none | no state | nothing | `fromNoState`, as today |
| `state` or `file` | that one | nothing | none |
| `in_flight` holds a state | what is in it | `an apply never kept its state, so this one starts from what it left in <path>` | `the apply started from what one that was cut short left, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore` |
| `in_flight` is empty or gone, with a `state` or `file` | that one | `an apply never kept its state and left none in <path>, so this one starts from the state kept before it` | `fromOlderState` |
| `in_flight` holds anything else, with a `state` or `file` | that one | as today | `fromOlderState` |
| `in_flight` is empty or gone, with neither | no state | nothing, as today | `fromNoState` |
| `in_flight` holds anything else, with neither | nothing, it fails | as today | |
| `in_flight` is gone with its directory, whatever else there is | nothing, it fails | as today | |
| the `file` it would start from is gone or isn't a state | nothing, it fails before tofu runs | `tofu's state is over the allowance and <path>, which held it, is gone, so` with the end today's refusals have, `unnamed`. For content that isn't a state, `holds none` in place of `is gone` | |

"Empty or gone" has the file's directory there, as in section 5.5.

- [ ] **Step 1: Write the failing tests**
  - `TestEntriesNumbersASecondApply`: applies of `a`, `b`, `a` and `a` in one plan are `tofu apply -target=a`, `tofu apply -target=b`, `tofu apply -target=a (2)` and `tofu apply -target=a (3)`, the plan is valid, and each step's `Say` has the command without the number.
  - `TestApplyAfterOneCutShort`, extended with what each row says and with its caveat when tofu then fails.
  - `TestApplyOverTheAllowance`, changed: the document is `Kept{File: b.path()}` with nothing in flight, and the next apply says nothing of one cut short.
  - `TestApplyLosesNoStateOverTheAllowance`: one over the allowance is kept in a file. The next apply runs in the same scratch directory and is killed once tofu has emptied the state file, played by keeping what the document had while tofu ran. The apply after it starts from the whole state. The same with a state that can't be put back.
  - `TestApplyWhoseStateFileIsGone`: the document is `Kept{File: <gone>}`. The apply fails before tofu runs, with the text of the last row, and the document stays as it was. The same for a file that was cut off.
  - `TestApplyReadsAnOlderDocument`: `{"in_flight": "<file with a state over the allowance>"}` starts from that file.
- [ ] **Step 2: Run them.** `go test ./tofu -run 'Entries|Apply' -v`, expected: FAIL.
- [ ] **Step 3: Implement.** A state over the allowance that an apply starts from is written to `<file>.started` before tofu's own file, and the document has that path as `file` while tofu runs. So no moment has the only copy in the file tofu writes. `.started` is removed once another state is kept. The comment on `startingState` says what the table says.
- [ ] **Step 4: Run** `go test ./tofu -race` and `just test`. Expected: PASS.
- [ ] **Step 5: Commit** `tofu: Number a second apply of the same targets`, `tofu: Keep where a state over the allowance is`, `tofu: Say which state an apply starts from`, and `docs:` for section 5.5 ("A tool's state", with the table) and 6.6.

---

### Task 9: A node that never answers

**Files:**
- Create: `module/silent.go`
- Modify: `module/observe.go` (`Observe`), `module/target.go` (`Target`, `connect`, `HTTPClientOver`), `incusos/client.go` (`first`)
- Test: `module/silent_test.go`, `cluster/silent_test.go`, `linstor/silent_test.go` (all new, since 10c changes `cluster/module_test.go` and `linstor/device_test.go`), `incusos/client_test.go`

**Interfaces:**
- Produces: an unexported `silent *silence` in `Target`, nil outside an observation, and in `silent.go`:

```go
// silence is what one observation learns of the hosts that take a request and never answer. A key is a request's host and its ?target=.
type silence struct{ /* mu, answered, silent by key */ }

// wrap is next, which fails at once for a key that is silent and learns from every other request.
func (s *silence) wrap(next http.RoundTripper) http.RoundTripper
```

- [ ] **Step 1: Write the failing tests**
  - `TestSilence`, on a `RoundTripper` that a test controls:
    - a request that was connected and ran out of time makes its key silent, and the next one fails without a round trip, with `<host> took a request and didn't answer in time, and is not asked again in this observation`
    - a key that answered before is never silent
    - neither a refused dial nor a cancelled context makes one silent
    - the same host with another `target` is asked
  - `TestAnObservationAsksASilentNodeOnce` in `cluster/silent_test.go`, with `incusos` and `cluster`: node-1 takes a request and holds it until the test ends, node-2 answers. `RequestTimeout` is a second. After `module.Observe` node-1 has had one request for `/os/1.0…` and none for `/1.0` after it. Both parts have node-1 unread with a reason, and node-2 read. A second observation, with node-1 answering again, reads it.
  - `TestAnObservationReadsASizePastASilentContainer` in `linstor/silent_test.go`, a whole `module.Observe` with `incusos`, `cluster` and `linstor`. The size of an exact volume is read through a container, over a request for SFTP to the cluster's server, without a `?target=`. The container `a-silent` of node-1 takes that request and never answers, not even with a status, and `b-app` on the same member has the file. The server is asked for `b-app`'s SFTP after `a-silent`'s time was up, and the volume has node-1's size and no reason for it unread. `DialTimeout` is a second, as in `TestObserveSizesPassesOverASilentContainer`.
  - `TestAHangingMemberLeavesTimeForTheFallback` in `incusos/client_test.go`: the node's own address refuses, one of two `Via` members holds the request, the other refuses, and the fallback listener answers. With a context of 3 seconds `Get` succeeds within it and `Route()` is `RouteFallback`.
  - `TestTheDirectRouteKeepsItsTime`: a node that answers after two thirds of the context's time, with two `Via` members, is read directly.
- [ ] **Step 2: Run them.** Expected: the first fails to build, the second sees requests of both modules, the third ends with `context deadline exceeded`.
- [ ] **Step 3: Implement.** `Observe` gives the modules a copy of the target with a fresh `silence`, made after the core is read. `connect` and `HTTPClientOver` put it around `Wrap`, so the log has no request that never went out. In `first`, when ctx has a deadline, a hop of `RouteMember` gets the time left divided by the hops left, itself included. Every other hop gets what is left.
  - Every client of a target shares its `silence`, a copy from `To` included, and a key's host is `host:port` as the request's URL has it. That is what makes the read of the sizes safe: `newInstanceFiles` asks the same server for `GET /1.0` by `Target.Cluster` before any request for SFTP, so the server has answered and is never silent.
  - To see the test of the sizes rest on that, have `silence` forget once by hand what answered. The test has to fail. Should it fail without that, a request that asks for an upgrade gets its path into its key too.
  - An answer's body is passed on as it is. linstor writes to the one of an SFTP upgrade, so a body in a wrapper breaks it.
- [ ] **Step 4: Run** `go test ./module ./incusos ./cluster ./linstor -race`. Expected: PASS.
- [ ] **Step 5: Commit** `module: Ask a silent node once in an observation`, `incusos: Share a read's time among the member routes`, and `docs:` for sections 5.5, 6.2 and 13.

---

### Task 10: The unit tests that prove too little

**Files:**
- Modify: `runtime/power_test.go` (`TestFormedPrintsItsReportWhenItChanges`), `runtime/workspace_test.go` (`TestCheckSeam` goes)

- [ ] **Step 1: Split `TestFormedPrintsItsReportWhenItChanges`** so that no assert rests on a window of time.
  - The printing: node-1 is stopped. node-2 answers 503 twice, then that it isn't clustered, and its handler cancels the context given to `Formed` at its fifth answer. The waiting lines are two, the first with node-2's 503 and the second with node-2 not clustered, each naming node-1 once, and `Formed` gives `context.Canceled`.
  - The deadline, `TestFormedTimesOut`: with 100 ms it gives `runtime.ErrTimeout` and names node-1. It asserts nothing about what was printed before.
- [ ] **Step 2: Delete `TestCheckSeam`** once each of its cases is found in `cli/seam_test.go`. A case that isn't there moves there.
- [ ] **Step 3: Run** `go test ./runtime -run Formed -race -count=200` and `just test`. Expected: PASS.
- [ ] **Step 4: Commit** `runtime: Test Formed without a window`, `runtime: Drop a test cli has`.

---

**Stop here until 10c is merged.** Then `git fetch origin` and `git rebase origin/main`. Both branches change `docs/SPEC.md`, in 5.6, 5.8, 6.2 to 6.4 and 14. Keep both sides, then read 14's entry for 10d again, since 10c adds an item to it. At `b6343d7` it is the only file that both change. 10c also changes `cluster/poweron.go`, where it adds `StartInstance`, and Task 11 starts from that version. `cluster/poweroff.go` is this branch's alone, by Task 4. 10c goes on until its merge, so compare `git diff --name-only` of both against the old `main` first, and read each file on both lists after the rebase, not only those that conflict. Run `just check` and `just test` before going on.

---

### Task 11: A resumed power-on goes by what is kept now

**Files:**
- Modify: `cluster/poweron.go` (`planPowerOn`, `startStep`, `pick`, `clearListStep`, `nothingLeftToStart`)
- Test: `cluster/poweron_test.go`, `runtime/poweron_test.go`

**Interfaces:**
- Consumes: `plan.Action.Kept(ctx, owner) (json.RawMessage, error)` and `plan.Action.Keep`, both there.
- Produces: `func keptNow(ctx context.Context, a *plan.Action) (Kept, error)`, and `func (k Kept) entry(e StoppedApp) StoppedApp`, the entry kept now for e's app, e itself without one.

- [ ] **Step 1: Write the failing tests**
  - `TestAResumeStartsAnAppWhoseStartFailed` in `runtime/poweron_test.go`: Incus sets `last_used_at` on the start of `x`, the start fails, and `x` stays Stopped. The power-on fails, and the kept list has `x` with the new `last_used_at`. The resume starts `x` and ends as done with nothing kept. The same with `--all-stopped`, which began with nothing kept.
  - `TestAResumeThatCannotStartAnAppIsNotDone`: the same, and the resume's start fails too. It fails, and the postcondition or the step names `default/x`.
  - `TestAnAppSomeoneStartedMeanwhileIsLeftAlone`: `x` is started and stopped by someone between the failure and the resume. The resume leaves it alone and says so, as today.
  - `TestClearingTheListAgainBringsNoEntryBack` in `cluster/poweron_test.go`: the step runs with `x` Running and removes it, then again with `x` in Error. The list stays without `x`.
- [ ] **Step 2: Run them.** `go test ./cluster ./runtime -run 'Resume|SomeoneStarted|Clearing' -v`, expected: FAIL, the first with the resume done and `x` stopped.
- [ ] **Step 3: Implement.**
  - The start step replaces each entry by the one kept now before it picks. Once its starts have ended, it reads again each app that failed. One that is Stopped with another `last_used_at` than its entry's was changed by this start, since the entry counted when the step picked it. Its entry is kept with the new time, all of a step's in one `Keep`, added when the list lacks it.
  - The step `clear the list of stopped apps` goes through what is kept now, and is planned whenever the plan starts an app or has a list.
  - `nothingLeftToStart` takes each entry from the model's `Kept` where that has the app.
- [ ] **Step 4: Run** `go test ./cluster ./runtime ./linstor -race`. Expected: PASS.
- [ ] **Step 5: Commit** `cluster: Go by the list kept now on a resumed power-on`, and `docs:` for section 6.3.

---

### Task 12: The names of LINSTOR's pools are settings

**Files:**
- Modify: `linstor/settings.go`, `linstor/steps.go`, `linstor/join.go`
- Test: `linstor/settings_test.go`, `linstor/join_test.go`, `linstor/bootstrap_test.go`

**Interfaces:**
- Produces, in `Settings`:

```go
OSPool      string `json:"os_pool,omitempty" yaml:"os_pool,omitempty"`           // the IncusOS pool on a member's drives, linstor when ""
StoragePool string `json:"storage_pool,omitempty" yaml:"storage_pool,omitempty"` // LINSTOR's storage pool on it, linstor when ""
```

  `SettingsOf` fills both, as it fills `PlaceCount`. The constants `osPool` and `storagePool` become the one default. The volume and its use stay `linstor`, since IncusOS names the use.

- [ ] **Step 1: Write the failing tests**
  - `TestSettingsNameThePools`: without the keys both are `linstor`. With `{os_pool: data, storage_pool: fast}` they are those. A pool `data` of module cluster is refused with `pool data of module cluster and LINSTOR's storage would both be the IncusOS pool data on a member`, and a pool `linstor` of module cluster is then fine.
  - `TestASectionWithoutTheNamesKeepsItsKey`: the JSON of a section without the two keys has neither, so no layer is rebuilt.
  - `TestJoinUnderOtherNames`: with a resource group that places on `fast` and the section above, the join's gates pass and its steps create the IncusOS pool `data` and the storage pool `fast`. With the names unset the gate refuses, and its text ends with the way out: `Name it in the linstor section, storage_pool: fast, with os_pool for the IncusOS pool it is on`. The old LINSTOR entry of `noOldStoragePool` is looked for under the set names.
  - `TestStoragePoolUnderOtherNames` in `bootstrap_test.go`: the request is `POST /v1/nodes/node-1/storage-pools` with `"storage_pool_name":"fast"` and `"StorDriver/StorPoolName":"data/linstor"`, and Incus's pool gets `linstor.resource_group.storage_pool: fast`.
- [ ] **Step 2: Run them.** `go test ./linstor -run 'NameThePools|KeepsItsKey|OtherNames' -v`, expected: FAIL to build.
- [ ] **Step 3: Implement.** `placesOnStoragePool` takes the settings, as `noOldStoragePool` does. `git grep -n 'osPool\|storagePool\b' linstor` then finds the default alone.
- [ ] **Step 4: Run** `go test ./linstor -race`. Expected: PASS, no existing test changed but for the refusal's text.
- [ ] **Step 5: Commit** `linstor: Take the names of its pools from the section`, and `docs:` for section 6.4 (the section's keys, the fixed names) and section 14's Lifts.

---

### Task 13: The driver of `just example`

**Files:**
- Modify: `test/example/example_test.go`, `justfile` (`example`), `docs/TESTING.md` (its paragraph on `just example`)
- Test: `test/example/left_test.go` (new, without the build tag `example`), `test/example/left.go` (new)

**Interfaces:**
- Consumes: `suite.AppendLine`, `suite.LayerStates`.
- Produces, in `left.go`, without the build tag, so `just test` runs its tests:

```go
// files is what a directory holds, by path from it, .git left out: a file's mode, size and SHA-256, and for one that can't be opened its time of change in place of the sum.
func files(dir string) (map[string]string, error)

// changes are the paths that differ between two of files, each with what happened to it: "added", "changed" or "removed", sorted.
func changes(before, after map[string]string) []string
```

- [ ] **Step 1: Write the failing tests** `TestFiles` and `TestChanges`: a file added below a new directory, one edited, one removed, one with mode 0 left alone, and a change under `.git`, which isn't listed.
- [ ] **Step 2: Run** `go test ./test/example -run 'Files|Changes' -v`. Expected: FAIL to build.
- [ ] **Step 3: Implement both, then the driver.**
  - `marker` keeps `files` of the copy at its end. `nowhere` fails with the `changes` since, so with any file Virga wrote there, whatever is in it.
  - The state directory is `$TMPDIR/virga-example/<name>/state`, emptied as an example's run starts and once `project` has found no environment of its name. A failed run's stays for whoever looks into it.
  - Each example gets a context of 150 minutes, over the 120 of `virga test`. Its commands are interrupted once it is over, and the example fails with `<name> took over 150 minutes`.
  - `appendLine` goes for `suite.AppendLine`, and `states` parses with `suite.LayerStates`. `project` stays, since the suite's reading fails the test when there is no project.
  - The recipe passes `-timeout 0`, and its comment says that the driver bounds each example.
- [ ] **Step 4: Run** `go vet -tags example ./test/example`, `go test ./test/example` and `just check`. Expected: PASS. The driver itself runs in Task 14.
- [ ] **Step 5: Commit** `tests: Search the copy an example runs in`, `tests: Start each example on an empty state directory`, `tests: Bound each example by itself`, `tools: Leave an example's timeout to its driver`, and `docs:` for `TESTING.md` and section 10.2.

---

### Task 14: Prove it and close the phase

**It runs last, after Task 19.** Every step but the first starts virtual clusters, for which the user gave the word after the rebase.

- [ ] **Step 1:** `just check` and `just test` on the branch's head.
- [ ] **Step 2:** `just system`, all areas, since the engine changed.
- [ ] **Step 3:** `just example all`.
- [ ] **Step 4:** By hand on a copy of `examples/cluster-basic`, with its `virga/` on this checkout, once from a terminal and once by a signal to `virga test` alone:
  - Ctrl-C during the apply of `platform`. `virga test` ends within 45 seconds, no `tofu` process is left, and the project's `user.virga.kept.tofu` has a `state` and no `in_flight`. `virga test` again passes.
  - `cluster.PowerOff` bound to a script that writes a file and then asks each member's IncusOS API to power off, through the client configuration it is given. The next `virga test` builds the layers through it, so the file is there. An edit of the script has the test after that build them again, and none without an edit.
- [ ] **Step 5:** Close section 14's entry in a `docs:` commit: what it delivered, what it was proven by with the commit, and what is settled. Move whatever is deferred into the Delivers of a later phase by name.
- [ ] **Step 6:** Ask before pushing. The pull request's title says what changes, with no phase in it, for example `Run bound commands in a layer's build, and end what an interrupt leaves`.

## Added after the rebase

10c put six items for linstor's part in the update and in a member's reboot into section 14's entry for 10d. Tasks 15 to 19 are those, one after the other since all change `linstor`. They run after Task 13 and before Task 14, which stays the proof of the phase and runs last.

What they decide:

15. **A gate that can't be judged says so, and what keeps it from being judged is reported by one gate.** The engine gets the third answer, since a gate that passed in silence would claim to have looked. It never counts as passed, in the lines and in `--json`, and it names the gate it waits on. When that one doesn't refuse, it refuses itself.
16. **An update that can't tell whether a member is behind is refused,** also when nothing else is to do and with `--stage-only`. It doesn't know that the cluster is updated, and exit code 0 would say it is. The same state already refuses an update that has something to do, by the gate on the sync before the stage. The refusal names what couldn't be read and the way on.
17. **The apps that ran on the controller's member are kept before its evacuation.** A resume plans from a model that has them stopped, so without the list it would end as done with an app down, the flaw that Task 11 closes for the power-on. An app stopped by hand during the reboot is started again too, since Incus records it as it records one whose start failed. Incus's own restore starts what the evacuation stopped and leaves one stopped by hand, `restoreClusterMember` in `cmd/incusd/api_cluster_evacuation.go` at 7.8.0.

---

### Task 15: The re-attach remedy takes the right replica, and the next one

**Files:**
- Modify: `linstor/reattach.go`, `linstor/reboot.go` (the wait `<member> can be restored`)
- Test: `linstor/reattach_test.go`, `linstor/reboot_test.go`

**Interfaces:**
- Produces: `func reattachRemedy(first string) *plan.Remedy`, which takes a replica on the node `first` before another of its resource, `""` for no such node. `func reattachable(s *State, first string) []reattach`.

- [ ] **Step 1: Write the failing tests**
  - `TestSparedByTheLargestGroup`: five peers of a replica that is behind, where the first ones listed make a connected group of two and three others one of three with an up to date replica in it, six replicas in all with the tie breaker so that only the larger is enough. The replica is spared. Then every order of the peers gives the same answer.
  - `TestTheMembersOwnReplicaComesFirst`: replicas on node-1 and node-3 are both behind and both can be spared. The remedy of `node-3 can be restored` takes node-3's, and that of `LINSTOR is in sync with node-3 back` the first as today. When node-3's can't be spared it takes node-1's.
  - `TestAReattachGoesOnAfterNoAnswer`: the deactivation of the first resource's replica gets no answer and its activation works. The second resource's is re-attached too, the remedy counts as a fix, and its error names the first.
  - `TestAReattachThatLeavesAReplicaDownStops`: the activation fails after a deactivation that went out. The remedy ends there with today's final error and touches no other.
  - `TestNothingWasSent`: neither request can be dialed. The error ends with `so nothing was sent to it`, isn't final, names no `linstor resource activate`, no other replica is tried, and it counts as no fix.
- [ ] **Step 2: Run them.** `go test ./linstor -run 'Spared|OwnReplica|Reattach|NothingWasSent' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.** A resource has few replicas, so `spared` may look at every set of peers. Don't approximate.
- [ ] **Step 4: Run** `go test ./linstor -race`. Expected: PASS, `TestReattachable` unchanged but for its call.
- [ ] **Step 5: Commit** `linstor: Re-attach the replica that helps and go on after one`, and `docs:` for the remedy's bullets in 6.4.

---

### Task 16: A controller that doesn't answer is reported once

**Files:**
- Modify: `model/check.go`, `runtime/operate.go` (`patience`, `decided`, the waiting line), `linstor/power.go`, `linstor/reboot.go`, `linstor/join.go`, `linstor/checks.go`
- Test: `runtime/operate_test.go`, `linstor/power_test.go`, `linstor/reboot_test.go`, `linstor/join_test.go`

**Interfaces:**
- Produces, in `model`:

```go
// Unjudged marks err as the failure of a gate that couldn't be judged for a reason that the plan's gate of the name waitsOn reports. nil when err is nil.
func Unjudged(err error, waitsOn string) error

// WaitsOn is the gate that err, marked by Unjudged, waits on, false for any other error.
func WaitsOn(err error) (gate string, unjudged bool)
```

  and in `linstor`: `func unjudgedWithout(waitsOn string, check model.Check) model.Check`, whose failure is `model.Unjudged` when `gaveNothing` holds of it.

- [ ] **Step 1: Write the failing tests**
  - `TestAGateNotJudgedIsSaidOnce` in `runtime`: gate `a` refuses with `the controller wasn't read: no route`, gate `b` is unjudged for the same. The output has `gate a: refused, …` and `gate b: not judged, it waits on the gate a`, and the refusal gives the reason once, by `a`. In `--json` the event of `b` has the status `not judged` and that message, and no event has it as `ok`.
  - `TestAGateNotJudgedAloneRefuses`: `b` is unjudged and `a` holds, or the plan has no gate `a`. The line of `b` is `refused` with its own reason, the run is refused with that, and no step runs. Two gates that wait on each other both refuse.
  - `TestAGateNotJudgedHasPatience`: `a` may take 10 seconds, `b` has no time and is unjudged. The run waits for `a`, and once the controller is read `b` is judged on that model. With `b` refusing there for a reason of its own the run is refused at once.
  - `TestPowerOffNamesTheControllerOnce` in `linstor`, and the same for a reboot and a join: a model whose controller gave no answer, all gates asked. Exactly one gate is refused, for the power-off and the reboot the one on `Synced`, which has the way on. Each other that needs the controller names it, and none of them holds.
- [ ] **Step 2: Run them.** `go test ./runtime ./linstor -run 'NotJudged|ControllerOnce' -v`. Expected: FAIL to build.
- [ ] **Step 3: Implement.** A carried run that asks the gates, `virga operation` and `operateOnceGatesHold` go by the same rule. No gate that is judged on the plan's model alone hides behind one on the live model: such a one is unjudged only when the live model has the controller unread too.
- [ ] **Step 4: Run** `go test ./model ./runtime ./linstor ./incusos ./cluster -race`. Expected: PASS.
- [ ] **Step 5: Commit** `model: Let a gate say it wasn't judged`, `runtime: …`, `linstor: Report an unread controller once`, and `docs:` for 5.6 (gates) and 6.4.

---

### Task 17: A reboot and an update see what is behind before they start

**Files:**
- Modify: `linstor/reboot.go` (`BeforeReboot`), `linstor/update.go` (`NeedsReboot`), `incusos/update.go` (`RebootRequirer`, `toReboot`, the note), `test/hooked/hooked.go`
- Test: `linstor/reboot_test.go`, `linstor/update_test.go`, `incusos/hooks_test.go`, `incusos/update_test.go`

**Interfaces:**
- Changes: `RebootRequirer.NeedsReboot(c *model.Cluster, member string) (needed bool, unknown string)`, where `unknown` is why it can't be told, `""` when it can.

- [ ] **Step 1: Write the failing tests**
  - `TestRebootGateOnTheStagedSatellite`: node-2 has 1.36.0 staged while the controller is 1.35.3. `virga incusos reboot node-2` has the gate `node-2 starts the controller's satellite`, which refuses with both versions and what `toOneVersion` says. With the same version it holds. A resume has no such gate or one that holds, and its wait still judges it.
  - `TestARollHasNoGateOnTheStagedSatellite`: an update that changes the satellites' version, whose members have the old one staged when it is planned, isn't refused by it.
  - `TestAnUpdateThatCannotTellIsRefused`: every member runs the target and has staged no other. With node-2's satellite `OFFLINE` the gate `whether each member has to reboot is known` refuses with `whether node-2 has to reboot for its satellite isn't known, it is OFFLINE. Bring the satellite back and run the update again`. With the lists unread it refuses once for all members, with why they weren't read, how to start a controller that is stopped, and `run the update again`. Neither plan has the note `nothing to update`, a step or a wait. The same with `--stage-only`. With all known the plan has no such gate and today's note.
  - `TestAnUpdateWithWorkHasOneRefusal`: node-1 doesn't run the target and node-2's satellite is `OFFLINE`. The gate `LINSTOR is in sync` refuses as today, and there is no second one for the same.
- [ ] **Step 2: Run them.** `go test ./linstor ./incusos -run 'StagedSatellite|CannotTell' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.** The gate is `Unjudged` for an unread controller, by Task 16. A member is behind by what is known even when something else about it isn't. The gate is judged on the plan's model, as the one on the release is, since the plan was decided from it: a satellite that comes back meanwhile may need the reboot that this plan lacks.
- [ ] **Step 4: Run** `go test ./linstor ./incusos ./test/... -race` and `go vet -tags system ./test/...`. Expected: PASS.
- [ ] **Step 5: Commit** `incusos: Refuse an update that can't tell who is behind`, `linstor: Refuse a reboot into another satellite`, and `docs:` for 6.2 and 6.4.

---

### Task 18: Each end of an update and a reboot has a way on

**Files:**
- Modify: `incusos/update.go`, `incusos/reboot.go`, `linstor/update.go`, `linstor/checks.go`, `examples/cluster-linstor/virga/controller/install.go`
- Test: beside each, and `examples/cluster-linstor/virga/controller/module_test.go`

- [ ] **Step 1: Write the failing tests.** Each brings its end about through the plan's own entry, by name, and asks for the way on in what the run says last. Each way on has to work from the state the end leaves, so each test also makes the next plan and finds no gate of it that refuses for the same cause.
  - **A member booted a later OS than the target,** the wait `<member> runs <release>`: `Run virga operation abandon and the update again, which brings every member to the newest release`. The same for the older image picked at the boot menu, and for a check in the stage that staged a later release, where no member was rebooted and it says so.
  - **`ControllerUpgraded`** as the `Done` of a step: with a controller on an older version it says what `controllerRunsStaged` says. With one that isn't read, how to start it. With a member that has not staged the satellite, `resume the operation, which stages it`.
  - **`<member> and the others reach each other`,** and the wait before it, `<member> is ready and back in the cluster`: the member is still `Evacuated`, so `See to what the report names and resume the operation, which restores <member>. incus cluster restore <remote>:<member> brings back what can't wait`.
  - **An old size where one link is lost and another isn't known:** the refusal names the node whose link is lost and says what makes the size count: `Start a container on each of node-2 and node-3, or bring back the link between node-1 and node-2`, with the nodes that lack a reading.
  - **`upgrade LINSTOR's controller` with the instance stopped:** `linstor-controller isn't running. Start it with incus start <remote>:linstor-controller, then resume the operation`, and `incus cluster restore <remote>:<member>` in its place when its member is `Evacuated`. No install is tried.
- [ ] **Step 2: Run them.** Expected: FAIL, each on the missing way on.
- [ ] **Step 3: Implement.** No new kind of entry. A wait takes `OnFailure`, a step's `Done` has it in its error.
- [ ] **Step 4: Run** `go test ./incusos ./linstor -race`, and `go test ./...` in `examples/cluster-linstor/virga`. Expected: PASS.
- [ ] **Step 5: Commit** one per package, and `docs:` for 6.2 and 6.4.

---

### Task 19: An app that fails in Incus's own start is started again

**Files:**
- Modify: `linstor/state.go`, `linstor/observe.go` (what the module keeps), `linstor/reboot.go`
- Test: `linstor/reboot_test.go`, `linstor/state_test.go`, `runtime/` for the resume

**Interfaces:**
- Produces: `State.Kept`, with `Kept{Ran []cluster.Instance-ref by member}`, kept as `incusos` keeps its pools. Two steps, only for the member that the controller's instance runs on: `note what runs on <member>` before its evacuation, with `Keeps: true`, and `start what stopped on <member>` right after its restore.

- [ ] **Step 1: Write the failing tests**
  - `TestAnAppThatFailedInIncussOwnStartIsStarted`: on the controller's member an app ran, and after the restore it is Stopped there. The step starts it, and the reboot ends as done with it running. One that runs already, on that member or another, isn't touched. One that was stopped before the reboot isn't started. The controller's own instance isn't in the list.
  - `TestAResumeStillStartsIt`: that start fails, and the run fails with `default/app` named. The resume, planned from a model that has the app Stopped, starts it. When it can't, it fails again and doesn't end as done.
  - `TestTheListEndsWithTheReboot`: nothing is kept once the member's entries are done, and a list left by an abandoned reboot is replaced by the next one's.
  - `TestAMemberWithoutTheControllerHasNoSuchSteps`, in a reboot and in a roll. In a roll the list of one member doesn't replace what another field keeps.
- [ ] **Step 2: Run them.** `go test ./linstor ./runtime -run 'OwnStart|StillStarts|ListEnds|NoSuchSteps' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.** Incus may be starting the app at that very time, so a start that fails while the app then runs is no failure, as `cluster.StartInstance` has it, and the step's `Done` waits for the rest. 6.4 says that an app stopped by hand during the reboot is started again: Virga goes by what ran before the evacuation, as Incus's own restore does for what the evacuation stopped. It also says that Incus itself leaves one that was stopped by hand, and that Virga can't tell it from one whose start failed, since both are recorded as stopped.
- [ ] **Step 4: Run** `go test ./linstor ./cluster ./incusos ./runtime -race`. Expected: PASS.
- [ ] **Step 5: Commit** `linstor: Start what Incus's own start left stopped`, and `docs:` for 6.4 and 5.5's list of what is kept.

---

## Where each item of section 14 went

| Item | Task |
|---|---|
| A layer's build through the bindings, the key, the wait for the peers | 6 |
| A resumed power-on goes by what is kept now | 11 |
| A command that leaves a child, an interrupt after its exit | 2 |
| An interrupt of a scenario, its command and its apply | 7 |
| An operation's own command against `virga/` | 6 |
| Nothing checked isn't done | 3 |
| A carried power-off keeps the list | 4 |
| A configuration directory that can't be removed, a blank last line, a failed read of a person's wait, `INCUS_PROJECT` | 3 |
| A command that ignores SIGTERM | 2 |
| Two applies of the same targets, which state an apply starts from | 8 |
| tofu's output read as runtime's | 2 |
| `seam` on three inputs | 1 |
| Staging in `runtime` | 5 |
| Gaps in the unit tests: the window and `TestCheckSeam` | 10 |
| Gaps in the unit tests: a swapped file, an ignored file as root | 1 |
| Gaps in the unit tests: `c.Placement` | 6 |
| The driver of `just example` | 13 |
| A node that never answers, a member that hangs | 9 |
| The names of LINSTOR's pools | 12 |
| The re-attach remedy | 15 |
| A controller that doesn't answer is reported once | 16 |
| A reboot into another satellite, an update that can't tell | 17 |
| Each end has a way on | 18 |
| An app that fails in Incus's own start | 19 |
