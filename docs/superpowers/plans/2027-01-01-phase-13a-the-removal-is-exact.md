# The Removal Is Exact Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga cluster remove`, and what leads a person to it, say only what is true before a forced removal.

**Architecture:** Seven fixes that don't depend on each other, in `incusos`, `cluster`, `module`, `internal/engine` and `cli`. Each has a unit test beside its code. Two are also proven on virtual nodes: the start that refuses, and the model that `TestClusterRemoveAndRejoin` records again.

**Tech Stack:** Go 1.26.12, Incus 7.8.0's client. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-28-phase-13-a-node-is-replaced-design.md`, section "Phase 13a: the removal is exact". The designs it links are `2026-12-29-module-cluster-design.md`, `2026-12-29-module-incusos-design.md`, `2026-12-29-module-interface-design.md` and `2026-12-29-environments-design.md`, in the same directory.

## Global Constraints

- The branch is `phase-13a-the-removal-is-exact`, from `main` at `38e4eb4`.
- Code is Apache-2.0 compatible. Nothing is copied from GPL, AGPL or LGPL code.
- `just check` and `just test` pass at every commit. `just fmt` fixes what `just check` reports. Read `docs/TESTING.md` before you write or run a test, and `CONTRIBUTING.md` for the commit subjects: `<module>:`, `<package>:`, `cmd/virga:`, `tests:`, `docs:`. A commit covers one package where it can. A generated file never goes in the commit that changes the code.
- A code comment has one line and says what is, never what was. A doc comment on an exported name of `module`, `cluster` or `incusos` is documentation: as long as its reader needs, wrapped at 80 columns, in simple English.
- Docs use commas and full stops, no semicolons. Docs are written with the `/simple-english` skill.
- A design under `docs/superpowers/specs/` changes with the task that changes the behaviour, in a `docs:` commit of its own. Each task's last step names the document.
- No module API changes: no method of `module.Target` gets a new parameter, and no interface of `module` changes.
- Every incus command names its remote, `virga:` for test machines.
- Never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. Real output stays out of the repo.
- A run of `just test system` allows no edit of Go code beside it. Make sure that the host has free memory right before a run, as `docs/TESTING.md` asks, and run from a clean tree.
- Only the user makes a release. No tag is created, moved, deleted or pushed.
- The user's own infrastructure repository is never read.

## Review Focus

Each has a test in the task named, and the spec names none of them.

1. **A node that another node's port read, and that then reports a random port of its own.** The lost member wasn't tried on that port, so the note doesn't list it. Task 1, `TestObserveKeepsThePortsItTriedOnAnUnreadNode`.
2. **An `Evacuated` voter whose address accepts a connection while its Incus doesn't answer.** It doesn't count for the majority. Task 3, the second case of `TestRemoveCountsAnEvacuatedVoterWhoseIncusAnswers`.
3. **A remembered address that left the remote,** as after a repoint. `Target.Cluster` doesn't try it. Task 6, `TestClusterForgetsAnAddressThatIsNoCandidate`.
4. **A system-wide remote that doesn't name the removed member.** The step says what it says for any such remote, and nothing of a cost. Task 4, the last case of `TestRepointLeavesAGlobalRemote`.
5. **A lost node that is no member any more at the start.** The start doesn't refuse, and runs the power-on. Task 7, the second case of `TestStartEnvRefusesALostMember`.

## The files

| File | What changes |
|---|---|
| `incusos/state.go`, `incusos/module.go` | A node keeps the ports that were tried on its host. `FallbackUntried` goes by the node's own port alone. |
| `cluster/remove.go` | The note, the instance's line, the majority gate and the repoint. |
| `cluster/state.go`, `cluster/module.go` | `Instance.ConfigUnread`. |
| `module/answered.go` (new), `module/target.go`, `module/observe.go` | The address that answered last. |
| `internal/engine/power.go`, `cli/power.go` | The start that refuses. |
| `test/system/cluster/remove/remove_test.go` | The start with a lost member. |
| `test/models/lost.json` | Recorded again. |

---

### Task 1: The note on an untried fallback listener

**Files:**
- Modify: `incusos/state.go` (the type `Node`), `incusos/module.go:139-253`, `cluster/remove.go:91-93`
- Test: `incusos/module_test.go`, `cluster/remove_test.go`

**Interfaces:**
- Produces: the field `FallbackTried []int` of `incusos.Node`, with the tag `json:"fallback_tried,omitempty"`. `incusos.FallbackUntried(c *model.Cluster, node string) bool` keeps its signature.

- [ ] **Step 1: Write the failing tests in `incusos/module_test.go`**

Change `TestFallbackUntried`: after its first assertion, set `Fallback.Address` of node-2 to `":8445"` with `withNode`, and assert that `FallbackUntried(c, "node-1")` is still true. Its last case, with node-1's own address kept, stays false.

Add `TestObserveKeepsThePortsItTriedOnAnUnreadNode`, built as `TestObserveTriesTheFallbackPortOthersReport` beside it is. node-2 reports port P, node-1 answers on no route and its own port isn't known. Assert `got.Nodes["node-1"].FallbackTried` equals `[]int{P}`, and that a node that was read has a nil `FallbackTried`. Add a second case: node-3 is read only by port P and then reports another port Q of its own. Assert that node-1's `FallbackTried` is still `[]int{P}`.

- [ ] **Step 2: Run them and make sure that they fail**

Run: `go test ./incusos -run 'TestFallbackUntried|TestObserveKeepsThePortsItTriedOnAnUnreadNode'`
Expected: FAIL, the first on node-2's port and the second on a field that doesn't exist.

- [ ] **Step 3: Implement in `incusos`**

- `Node.FallbackTried []int`, with a doc comment: if the observation couldn't read the node and the node's own port isn't known, these are the ports at which it tried the node's fallback listener. They are the ports that other nodes report.
- `readByFallback` sets `FallbackTried` on the unread node that it returns, to the ports that it tried.
- `FallbackUntried` is `!s.Virtual && ok && n.Unread != "" && n.Route == "" && n.Fallback.Address == ""`. Its doc comment says: the observation behind c didn't try the listener at the node's own port, since neither an earlier model nor the node gave that port. `FallbackTried` of the node has the ports of other nodes that were tried in its place.

- [ ] **Step 4: Run the tests of `incusos`**

Run: `go test ./incusos`
Expected: PASS.

- [ ] **Step 5: Commit**

`incusos: Keep the ports tried on a node whose own port isn't known`

- [ ] **Step 6: Write the failing test in `cluster/remove_test.go`**

Change `TestRemoveNotesAnUntriedFallback`. Its second case no longer wants no note. With `incusos.From(c).Nodes["node-1"].FallbackTried = []int{8445, 9443}` it wants this first note:

```
IncusOS on node-1 was tried on its fallback listener at the ports that other nodes report, 8445 and 9443, and nothing answered. Its own port isn't known. A node whose Incus died while IncusOS runs answers only there, so check node-1 is down before you confirm
```

Add a case with `changeNode(c, "node-1", ...)` setting `Fallback.Address = "10.0.0.11:8445"`: no note about a listener. The case of no port at all and the case of a virtual cluster stay as they are.

- [ ] **Step 7: Run it and make sure that it fails**

Run: `go test ./cluster -run TestRemoveNotesAnUntriedFallback`
Expected: FAIL, the notes lack the new text.

- [ ] **Step 8: Implement in `cluster/remove.go`**

A function `fallbackNote(c *model.Cluster, member string) string` builds the note. If `FallbackTried` is empty, the note is today's text. If it has ports, the note is the text above, with the ports joined with `, ` and a last ` and `. If `incusos.FallbackUntried` is true, `planRemove` notes it.

- [ ] **Step 9: Run the tests of `cluster`**

Run: `go test ./cluster`
Expected: PASS.

- [ ] **Step 10: Commit**

`cluster: Say which fallback ports a removal's observation tried`

- [ ] **Step 11: Docs**

In `2026-12-29-module-incusos-design.md` and `2026-12-29-module-cluster-design.md`, change the sentences on the untried listener and its note to what the code does now. Commit: `docs: Say what the note on an untried listener names`.

---

### Task 2: An instance whose volume list failed

**Files:**
- Modify: `cluster/remove.go:306-314` (`instanceNote`)
- Test: `cluster/remove_test.go`

- [ ] **Step 1: Write the failing test**

Add a case to `TestRemoveNotesWhatItDeletes`, or a test `TestRemoveNotesAnInstanceWhoseVolumesWereNotListed` beside it. The model has node-1 lost, the instance `on("app", "node-1")` without a pool, and `cluster.From(c).VolumesUnread = "pool data: GET volumes: context deadline exceeded"`. Assert that the notes have `default/app: whether its data is kept isn't known` and that no note has `has no volume`. Assert that with an empty `VolumesUnread` the note is still `default/app has no volume`. Take the exact form of the instance's reference from `Instance.ref`.

- [ ] **Step 2: Run it and make sure that it fails**

Run: `go test ./cluster -run 'TestRemoveNotes'`
Expected: FAIL with `has no volume`.

- [ ] **Step 3: Implement**

In `instanceNote`, if `s.VolumesUnread != ""`, an instance without a pool gives `unknownData(i)`.

- [ ] **Step 4: Run the tests of `cluster`**

Run: `go test ./cluster`
Expected: PASS.

- [ ] **Step 5: Commit**

`cluster: Don't say an instance has no volume when a volume list failed`

---

### Task 3: The majority gate counts an `Evacuated` voter that answers

**Files:**
- Modify: `cluster/remove.go:154-201` (`keepsMajority`), `cluster/remove.go:57-75` (the help text of `Remove`)
- Test: `cluster/remove_test.go`

- [ ] **Step 1: Write the failing test**

Add `TestRemoveCountsAnEvacuatedVoterWhoseIncusAnswers`. Five voters as in `TestRemoveCountsAVoterThatJustWentDown`, node-1 lost, node-2 and node-3 `Online`, and both node-4 and node-5 `Evacuated`. The gate is `the database keeps a majority without node-1`. Three cases for the part's entries of node-4 and node-5:

| `cluster.Node` of both | The gate |
|---|---|
| `{Answers: true, Clustered: true}` | holds, 4 of 4 |
| `{Answers: true, Unread: "the read: context deadline exceeded"}` | fails: `without node-1, 2 of 4 database voters left are online or answer while evacuated, and a majority needs 3` |
| `{Answers: true}`, so read and not clustered | fails with the same text |

Add a fourth case where no member's address answers, as `forwarded` is built in the test beside it: the gate fails with the same text, since nothing shows that the evacuated voters are alive.

In `TestRemoveCountsAVoterThatJustWentDown`, the line that makes node-5 `Evacuated` with `memberAs(..., true)` still wants `2 of 4`, since `memberAs` doesn't set `Clustered`. Leave it, and add a comment of one line that says so.

- [ ] **Step 2: Run it and make sure that it fails**

Run: `go test ./cluster -run TestRemoveCountsAnEvacuatedVoterWhoseIncusAnswers`
Expected: FAIL on the first case.

- [ ] **Step 3: Implement**

In `keepsMajority`, if a voter's status is `Online`, it counts. If its status is `Evacuated` and its entry `n` has `n.Answers && n.Unread == "" && n.Clustered`, it counts too. A silent voter doesn't count, as today. The error's text keeps the word `online`. The comment of `keepsMajority` and the help text of `Remove` name the evacuated voter whose own Incus answers.

- [ ] **Step 4: Run the tests of `cluster`**

Run: `go test ./cluster`
Expected: PASS.

- [ ] **Step 5: Commit**

`cluster: Count an evacuated voter whose own Incus answers`

- [ ] **Step 6: Docs**

In `2026-12-29-module-cluster-design.md`, the passage on the majority gate of a removal gets the rule and its reason, as the spec's 13a section has them. Commit: `docs: Say which evacuated voter the majority gate counts`.

---

### Task 4: The repoint leaves a system-wide remote alone

**Files:**
- Modify: `cluster/remove.go:386-430` (`repoint`)
- Test: `cluster/remove_test.go`

- [ ] **Step 1: Write the failing test**

Add `TestRepointLeavesAGlobalRemote`, built as `TestRepointTheRemote` is. `INCUS_GLOBAL_CONF` is a temporary directory whose `config.yml` has the remote `home` at `https://10.0.0.11:8443,https://10.0.0.12:8443`. The user's `config.yml` has no remote `home`. Run the step `repoint the client's remote off node-1` and assert:

- `Do` returns nil.
- Both files have the same bytes as before.
- The step said exactly one line, where `<global>` is the path of the global `config.yml`:

```
remote home is system-wide, in <global>, so it is left as it is. It still has https://10.0.0.11:8443, so each connection to the cluster tries that address first and walks past it, in the rest of this operation and in every later command. Take https://10.0.0.11:8443 out of the remote in <global>
```

Last case: the global remote is at `https://10.0.0.12:8443` alone. The files don't change, and the line is `remote home is system-wide, in <global>, and doesn't name https://10.0.0.11:8443, so it is left as it is`.

- [ ] **Step 2: Run it and make sure that it fails**

Run: `go test ./cluster -run TestRepointLeavesAGlobalRemote`
Expected: FAIL, the global remote is written into the user's file or the line differs.

- [ ] **Step 3: Implement**

In `repoint`, after the remote is found: if `r.Global` is true, say one of the two lines and return nil before any save. The path is `conf.GlobalConfigPath("config.yml")`. If the address is the first of `r.Addrs`, the line has the words `tries that address first`. If it isn't the first, the line says `tries that address too` in their place. Add that case to the test.

- [ ] **Step 4: Run the tests of `cluster`**

Run: `go test ./cluster`
Expected: PASS.

- [ ] **Step 5: Commit**

`cluster: Leave a system-wide remote alone in a removal's repoint`

- [ ] **Step 6: Docs**

In `2026-12-29-module-cluster-design.md`, the passage on the repoint step says what it does for a system-wide remote and what that costs. Commit: `docs: Say what a removal does with a system-wide remote`.

---

### Task 5: The model marks an instance whose config Incus didn't give

**Files:**
- Modify: `cluster/state.go:209` (the type `Instance`), `cluster/module.go:627` (`instanceFrom`)
- Test: `cluster/module_test.go`, `cluster/recorded_test.go`
- Generated: `test/models/lost.json`

**Interfaces:**
- Produces: the field `ConfigUnread bool` of `cluster.Instance`, with the tag `json:"config_unread,omitempty"`.

- [ ] **Step 1: Write the failing unit test in `cluster/module_test.go`**

Add `TestObserveMarksAnInstanceWithoutItsConfig`. Use the fake server that the other tests of `Observe` in this file use. It lists two instances: one with `Config` and `ExpandedConfig` nil, `Status: "Error"` and `Location: "node-1"`, and one with `Status: "Error"` and `ExpandedConfig: map[string]string{"volatile.uuid": "x"}`. Assert that the first has `ConfigUnread` true and the second false.

- [ ] **Step 2: Run it and make sure that it fails**

Run: `go test ./cluster -run TestObserveMarksAnInstanceWithoutItsConfig`
Expected: FAIL, no such field.

- [ ] **Step 3: Implement**

`instanceFrom` sets `ConfigUnread: len(i.Config) == 0 && len(i.ExpandedConfig) == 0`. The doc comment of the field says:

- If Incus gave no config for the instance, it is true. Incus gives none for an instance that it couldn't render, such as one on a member that it can't reach. A broken instance on a member that answers is another cause, so the mark doesn't say that the member is down.
- Then `Evacuate`, `StopPriority`, `AutostartPriority` and `HostShutdownTimeout` are empty because they weren't read, and an empty value isn't the default.
- The status `Error` isn't the sign, since Incus gives such an instance the name, the project, the location and the status `Error` only, and an instance that it did read can have that status too. An instance that Incus read always has `volatile` keys.

Use the field names that the type has for the four values.

- [ ] **Step 4: Run the tests of `cluster`**

Run: `go test ./cluster`
Expected: PASS.

- [ ] **Step 5: Commit**

`cluster: Mark an instance whose config Incus didn't give`

- [ ] **Step 6: Record `lost.json` again**

Run, from a clean tree: `VIRGA_RECORD=$PWD/test/models just test system cluster -run TestClusterRemoveAndRejoin`
Expected: PASS. `git status` shows `test/models/lost.json` and `test/models/removed.json` changed. Read the diff: `virga-probe-node-1` on node-1 has `"config_unread": true`, and no instance on another member has the key. If the diff has more than that and timestamps, stop and report it.

Commit both files alone: `tests: Record the models of a lost node again`.

- [ ] **Step 7: The decide test on the recorded model**

In `cluster/recorded_test.go`, add `TestALostMembersInstanceIsMarked`: on `recorded(t, "lost.json")`, each instance whose `Member` is `node-1` has `ConfigUnread` true, there is at least one, and each instance on another member has it false.

Run: `go test ./cluster -run TestALostMembersInstanceIsMarked`
Expected: PASS.

Commit: `cluster: Read the mark of a lost member's instance on a recorded model`.

- [ ] **Step 8: Docs**

In `2026-12-29-module-cluster-design.md`, the sentence at "Incus lists an instance on a member it can't reach" names the mark, and says "such as on a member that Incus can't reach", since that isn't the only cause. Commit: `docs: Name the mark of an instance without its config`.

---

### Task 6: A module's connection reaches a member that answers

**Files:**
- Create: `module/answered.go`
- Modify: `module/target.go:148` (the type `Target`), `module/target.go:291-318` (`Cluster`), `module/observe.go:43-51` (`Observe`), `module/observe.go:139-166` (`readCore`)
- Test: `module/answered_test.go` (new), `module/export_test.go`

**Interfaces:**
- Produces, all unexported in the package `module`:

```go
// answered is the URL of the server that answered a target last, shared by every copy of the target.
type answered struct{ url atomic.Pointer[string] }

func (a *answered) note(url string)                  // a nil a notes nothing
func (a *answered) first(urls []string) []string     // urls, with the noted URL moved to the front if it is among them. A nil a gives urls.
```

- The field `answered *answered` of `Target`, nil until an observation used the target.

- [ ] **Step 1: Write the failing tests in `module/answered_test.go`**

Use two `httptest` TLS servers that answer `GET /1.0` as an Incus member does, as the tests in `module/observe_test.go` build them, and one listener that accepts a connection and never answers, as the tests in `module/silent_test.go` build it. The target has `Entries` of the hanging address first, then the two servers.

- `TestClusterTriesTheAddressThatAnsweredFirst`: after `module.Observe(ctx, t, nil)`, a call of `t.Cluster(ctx, c)` returns in less than one second and the hanging listener saw no new connection. This is the spec's "test whose first address hangs", and it proves the seed from the core.
- `TestClusterWithoutAnObservationTriesInOrder`: on a target that no observation used, `Cluster` reaches the hanging listener first. Bound the test with a short `DialTimeout`-independent context, and assert only the order of the connections.
- `TestClusterForgetsAnAddressThatIsNoCandidate`: after the observation, take the answering address out of `t.Entries`. `Cluster` doesn't connect to it, and returns the next that answers.
- `TestClusterRemembersWhatItReached`: the target has a memory that names no candidate. After one `Cluster` call that walked past the hanging address, a second call sees no new connection at the hanging listener.
- `TestCopiesOfATargetShareTheAddress`: after the observation, 20 goroutines call `Cluster` at once, half on `t.To(c, name)` for a node with an `OwnCertificate` and half on `t`. The test passes under `-race`, and the hanging listener sees no connection.

If a test needs a private name, add a helper to `module/export_test.go`.

- [ ] **Step 2: Run them and make sure that they fail**

Run: `go test ./module -run 'TestCluster|TestCopiesOfATarget' -race`
Expected: FAIL, the first after about 5 seconds at the hanging address.

- [ ] **Step 3: Implement**

- `module/answered.go` has the type and its two methods.
- If `t.answered` is nil, `Observe` sets it to `&answered{}`, before `observed := *t`. So every copy of the run's target shares it, also the copies of `Target.To`.
- `readCore` calls `t.answered.note(r.candidate)` where it takes the core from a candidate.
- `Cluster` walks `t.answered.first(urls)`, and notes the URL that it returns a server for.
- The doc comment of `Cluster` says: it tries the server that answered the target last first, while that server is among those that the call tries, and then the others in order.

The core can give the address, so the plan has nothing to say of a core that can't.

- [ ] **Step 4: Run the tests of `module` with the race detector**

Run: `go test ./module -race`
Expected: PASS.

- [ ] **Step 5: Commit**

`module: Try the server that answered last first`

- [ ] **Step 6: Docs**

In `2026-12-29-module-interface-design.md`, the passage on `Target.Cluster` says in which order it tries the servers. Commit: `docs: Say in which order a module's connection tries the servers`.

---

### Task 7: `virga env start` refuses when a lost node is still a member

**Files:**
- Modify: `internal/engine/power.go:172-320` (`StartEnv`, `powerOn`, `operateOnceGatesHold`), `cli/power.go:20-41` (the help)
- Test: `internal/engine/power_test.go`, `test/system/cluster/remove/remove_test.go`

**Interfaces:**
- Produces, unexported in `internal/engine`:

```go
// noLostMember fails for good when c lists one of lost as a member, and names the removal.
func noLostMember(e *env.Env, lost []string) model.Check
```

- [ ] **Step 1: Write the failing unit test in `internal/engine/power_test.go`**

Add `TestStartEnvRefusesALostMember`, built on the fakes that the table at line 384 uses. node-1 is lost in the environment and the model lists it as an `Offline` member. Assert:

- `StartEnv` returns within one round, far below `FormedDeadline`. Bound it with a context of 5 seconds.
- The error's text is:

```
node-1 is lost and is still a member of the cluster, and the power-on needs every member online. Run virga cluster remove node-1 --env <env>, then virga env start <env> again
```

- The error doesn't wrap `ErrTimeout`. If every machine ran already, it wraps `ErrRefused`. If `StartEnv` started a machine, it doesn't.
- No operation was started: the run recorded none, and the module's power-on wasn't planned beyond its gates.

Second case: node-1 is lost and the model doesn't list it as a member. `StartEnv` runs the power-on and returns nil.

With two lost members the text names both: `node-1 and node-3 are lost and are still members of the cluster`, and one `virga cluster remove` for each, joined with `, then `.

- [ ] **Step 2: Run it and make sure that it fails**

Run: `go test ./internal/engine -run TestStartEnvRefusesALostMember`
Expected: FAIL, the first case by its context's deadline.

- [ ] **Step 3: Implement**

- If a lost node is in `c.Members`, `noLostMember` returns `model.WontRecover` of the error above. A model without a list of the members gives nil, so the gates' own report shows.
- `operateOnceGatesHold` takes the lost nodes. The check of its wait asks `noLostMember` first, then `gatesHold`. The wait in `held` ends at once on an error that wraps `model.ErrWontRecover`, so the refusal comes at the first observation that lists the members, and `r.Operate` isn't reached.
- The error that `StartEnv` returns for this case is the text above alone, without the wait's name before it. It wraps `ErrRefused`. If `StartEnv` started a machine, it passes the error through `afterChange`, as it does for any refusal of the power-on.
- The doc comment of `StartEnv` loses the sentence that the plan of the power-on waits for a lost member, and says that `StartEnv` refuses instead.

- [ ] **Step 4: Run the tests of the engine**

Run: `go test ./internal/engine`
Expected: PASS.

- [ ] **Step 5: Commit**

`engine: Refuse to power on while a lost node is a member`

- [ ] **Step 6: The help of `virga env start` in `cli/power.go`**

Replace the paragraph that starts `If a lost node is still a member of the cluster` with:

```
If a lost node is still a member of the cluster, this command refuses the power-on as soon
as the cluster lists its members, because virga cluster poweron needs every member online.
No operation is started. Take the node out of the cluster with virga cluster remove, and
run this command again.
```

Run: `go test ./cli ./cmd/...` and `just check`
Expected: PASS. If a test holds the help's text, change it with the help.

Commit: `cmd/virga: Say that env start refuses while a lost node is a member`. If `git log --oneline -- cli/power.go` shows another prefix for this file, use that one.

- [ ] **Step 7: Try a forced stop while a node is lost**

What `virga env stop --force <env>` does while a node is lost isn't proven. Before you write the system test, try it on an environment at `cluster.Clustered` with node-1 lost and not removed. If it refuses, or waits for the lost machine, stop and report that as a finding with the command's output. Don't work around it inside the test.

- [ ] **Step 8: The system test in `test/system/cluster/remove/remove_test.go`**

Add `TestEnvStartRefusesALostMember` beside the test that ends at line 228, and build it as that test is. In this order:

1. Start an environment at `cluster.Clustered` and lose node-1 with `suite.Lose`, without removing it. Assert `l.RequireLost(t, "node-1")`.
2. Stop the machines with `virga env stop --force <env>`, since a power-off needs every member.
3. `virga env start <env>`: exit code 1, and stderr has `virga cluster remove node-1 --env <env>`. The command returns in less than 5 minutes.
4. `virga operation list --env <env>` shows no unfinished operation.
5. `virga cluster remove node-1 --env <env>` with the confirmation that the suite's `RemoveNode1` gives: exit code 0.
6. `virga env start <env>`: exit code 0, and stdout has `left down, lost: node-1`.
7. `cluster.Healthy` holds on an observation of the environment.

Add the test to the table of `docs/TESTING.md` beside `TestClusterRemoveAndRejoin`, in one sentence, for a user of the tests.

- [ ] **Step 9: Run the areas**

Run, from a clean tree: `just test system cluster env`
Expected: PASS. Note the time of each area for the pull request.

Commit: `tests: Add test for env start with a lost member`.

- [ ] **Step 10: Docs**

In `2026-12-29-environments-design.md`, the passage on a start with a lost member says that the start refuses, with which exit code, and that no operation is left. Commit: `docs: Say that env start refuses while a lost node is a member`.

---

### Task 8: The stage is built

- [ ] **Step 1: Run everything once more**

Run: `just check && just test`
Expected: PASS.

- [ ] **Step 2: The roadmap and the phase's design**

`docs/ROADMAP.md`: the row of phase 13 says that stage 13a is built. In the phase 13 design, the 13a section's "Proven by" names the areas that ran. Write both with the `/simple-english` skill.

Commit: `docs: Phase 13a is built`.

- [ ] **Step 3: Look for a fact about upstream**

If the work found a fact about Incus or IncusOS that `docs/UPSTREAM.md` lacks, such as what Incus gives for an instance on a member that it can't reach, add its row. Commit: `docs: Add what Incus lists of an instance it can't reach`.

- [ ] **Step 4: Open the pull request and stop**

Push the branch and open the pull request. Its title says what the change does, without a phase label. Its text has no dates, and links the forge's runs at `code.hosaka.cc`.

Don't merge. Task 6 changes the connection of every module read on a real cluster. Before the merge the user runs one read-only `virga status --cluster` from the branch, on a remote that lists every member's address. The pull request's text says that this run is open.
