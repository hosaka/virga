# Phase 9c: Faster System Tests, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `just system` takes about 73 minutes on the development workstation where it takes 88, with every check it makes today still made by the test that makes it.

**Architecture:** A step and a wait can carry a probe, a question the run asks the cluster directly where a check needs a whole observation. The power-off's member steps and its last wait get one, a dial of the member's own address, so the cluster is observed once, for the postcondition. No test changes.

**Tech Stack:** Go 1.26.12, nothing new.

**Spec:** `docs/SPEC.md` section 14 "Phase 9c" as Task 1 writes it, and sections 5.6 "Steps" and "Waits", 6.3 "`virga cluster poweroff`" and 13. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- Work on the branch `faster-system-tests`, from `main`, never on `main`.
- The stage is 9c. It comes before phase 10 and renumbers nothing.
- **No test loses or moves a check.** No file under `test/system/` changes. A unit test that has to change to pass stops its task.
- **Start no `just system` before Task 5.** The baseline is measured already, below. Task 5 runs it once, and that run is the proof.
- **A run starts from nothing.** No environment is kept from one run to the next.
- **Out of scope: two environments at once.** It stays in section 13, as a flag that is off by default, since not every machine has the memory for it.
- Nothing of this stage is run against a real cluster. Name the remote in every incus command, `virga:` for test machines.
- The engine imports no module. `plan` and `runtime` are engine code, `cluster` is a module.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values: a probe is asked at once and then every 2 seconds. A check is still asked every 10 seconds. A dial has `module.DialTimeout`, 5 seconds. The power-off's deadlines stay at 15 minutes.
- Commits follow `CONTRIBUTING.md`: `docs:`, `plan:`, `runtime:`, `cluster:`, one package each, each passing `just check` and `just test`.
- Run `just fmt` before `just check`. Keep Bash output small.

## What was measured

From the run logs of two complete runs on the workstation, 88 minutes each, under `/tmp/virga-system/state/virga/runs/`, 2026-12-23 15:45 to 17:13 UTC and 2026-12-24 03:12 to 04:41 UTC. Read them, start no run.

- `installed` is built 8 times a run, 110 to 137 seconds each. `clustered` is built 5 times, 205 to 237 seconds each.
- 10 power-offs took 26 minutes in the first run, 152 to 186 seconds each.
- A test that starts from a restored `clustered` runs after 43 seconds.
- No power-on ran its remedy in either run, `grep -c 'remedy '` over both gives 0.

One power-off traced, in `20261224-040243-81406aae/log` from 04:05:38 to 04:08:31, 173 seconds:

| Part | Took | The member stopped answering after |
|---|---|---|
| `power off node-2` | 35 s | under 10 s |
| `power off node-3` | 45 s | 2 s |
| `power off node-1`, the leader | 49 s | 38 s |
| the wait `nothing answers at any member's address` | 25 s | all were off |
| the postconditions | 19 s | all were off |

With a probe every 2 seconds the three steps take about 12, 5 and 40 seconds, the last wait one round of dials, and the postconditions their 19. That is about 80 seconds, 90 less, and 15 minutes over 10 power-offs. Expected: 88 less 15, about 73 minutes.

## Decisions this plan makes

1. **A probe is a field of a step and of a wait,** `plan.Probe`, not a narrower observation. A member's `Done` reads one thing from the model, whether a connection is accepted at its address, and a dial answers that. An observation that reads less would need every module to know what to leave out.
2. **A step with a probe keeps its `Done`.** The run asks the probe, before `Do` and after it. `Done` still says how the step stands on the plan's model, which is what a plan's list prints, `done already` on a resume.
3. **A probe is asked every 2 seconds.** A dial costs a member nothing, and the traced members were off 2 and 10 seconds after they were asked.
4. **The whole cluster is observed once, by the postconditions.** The last wait gets a probe of every member at once. The postcondition stays a check, since a command or a person that carries the power-off out leaves the run nothing else to go by.
5. **The two things that lean on the power-off's observations are kept another way.** A member that is off already is skipped by its own probe, with no model. The run's earlier model is the one the plan was made from, or on a resume the recorded one, section 5.5, which `Operate` sets already.

## What was found and isn't built

Task 1 writes each of these into section 13, with its numbers.

### Layers shared between the tests of one run

Both ways to share, a clone into another environment and one environment that tests use one after another, need two tests whose layers have the same keys, and one of them must not assert that the layer was built. Of the 13 builds of a run, 2 qualify:

| Build | Test | Why another test's layer can't stand in |
|---|---|---|
| `installed`, `clustered` | `TestAdapter` | its scenario runs in the adapter's own binary, whose module is in `clustered`'s key, and its `delete` step deletes the environment |
| `installed` | `TestBootstrap` | its `create` step asserts that the three installs ran at once, from `virga env create`'s output |
| `installed`, one node | `TestCLI`, `TestEnvCreateRace` | another topology, and each tests the create |
| `installed`, `clustered`, older release | `TestLayers` | its `create` step asserts `built` for both |
| `installed`, `clustered`, release under test | `TestLayers` | its `release` step asserts `building` for both |
| `installed`, `clustered`, release under test | `TestLoseANode` | **nothing.** `harness.Start` takes them as it finds them. |
| `installed`, `clustered`, older release | `TestUpdate` | `TestLayers` prunes the older release's snapshots, a check of its own, before `TestUpdate` starts. Its `clustered` has another key too: `test/hooked` takes part in bootstrap and in both power operations. |

So 11 builds stay, and the ceiling is the same for a clone and for a shared environment: one `installed` and one `clustered`, about 3 minutes once the power-off is faster, 124 seconds and about 120 less a restore's 43.

- **A clone** needs the environment it clones from to exist, and each test deletes its own, three of them as a check. A fixture environment built only to be cloned from adds the builds it saves. A clone also has to answer for two /24s, so other node addresses in a formed cluster, the nodes' MAC addresses and the client certificate.
- **One environment, one test after another,** is how a repository's own scenarios run already, section 10.1. Between `TestLayers` and `TestLoseANode` it would couple two tests through their order, move `TestLayers`' check of `virga env delete` into the other test, and save 3 minutes that nothing asserts.

Neither is built. It pays once a test takes a layer it doesn't check.

### A first re-ask of `Done` after 2 seconds

Measured from the operation records of both runs, under `/tmp/virga-system/state/virga/operations/`: bootstrap, join and update ran 187 steps a run. 184 of them took under 2 seconds from their start to done, 59 seconds together, so their `Done` held when it was first asked. The other 3 are the update's reboots, 21 to 30 seconds each, whose `Done` held at the second or third re-ask because a reboot takes that long. No step's `Done` held at the first 10 second re-ask, so a first re-ask after 2 seconds saves 0 seconds a run. One wait held at its first re-ask, `node-3 is ready and back in the cluster` after 10.3 seconds.

### Observations while a member is down

An observation tries every route to a node whose own dial just failed. In the traced power-off, node-2's read cost 5 seconds for the dial of its address, 10 for `?target=node-2` through node-1, and 5 for its fallback listener on 8445, one after the other, and the cluster module's `?target=` reads of its pools came on top. Those that pay are the tests with a node down: `TestLoseANode`, whose node-1 is killed for most of its steps, `TestUpdate` in its reboots and in its `reinstall` step, and every power-off's one observation at the end, 19 seconds. In the second run, requests to a fallback listener or with `?target=` that failed after 2.5 seconds or more were 74 with 320 seconds in `TestLoseANode` and 25 with 158 seconds in `TestUpdate`. These sums count requests that ran side by side each in full, and include the tests' power-offs, which this stage shortens.

### An environment kept across runs

Not built, and not further work. A run starts from nothing.

## Review Focus

- **Members go off in quicker succession,** about 10 seconds apart where it was 35 to 45. That is accepted: each member has still stopped answering before the next is asked, which is the order section 6.3 asks for. A failed role handover would show as a power-on that runs its remedy, 2 minutes each. No unit test shows it. Task 5 counts the remedies of the run, 0 in both baseline runs, and stops on any.
- **A member that never goes off** fails its step at the deadline with `still answers at <address>`, not with a probe's dial error. Test in Task 4.
- **A resume after a member went off on its own** skips that member by its probe and sends it nothing. `TestResumePowerOffAsksAMemberThatDoesNotAnswer` holds it and has to pass unchanged, Task 4.
- **A name that stops resolving** counts as off only in the run that asked the member. `TestPowerOffEndsWhenTheNamesStopResolving` and `TestResumePowerOffWithoutTheNames` have to pass unchanged, Task 4.
- **An interrupt while a probe is polled** ends the step as failed with the context's error, never as done. Test in Task 3.

---

### Task 1: SPEC.md has the stage

**Files:**
- Modify: `docs/SPEC.md` sections 5.6, 6.3, 13, 14

- [ ] **Step 1: Add `### Phase 9c: faster system tests` to section 14, between 9b and 10**

Its content, in the section's own form:

- An opening line: a stage between two phases that changes how long Virga's own tests take, proven by `just system` on the reference topology.
- **Delivers:** a probe on a step and on a wait, section 5.6. The power-off asks a member it has turned off at its own address alone and observes the cluster once, section 6.3. What the stage found and didn't build is in section 13.
- The trace of "What was measured" above, as the reason.
- **Proven by:** left as one line, `one just system on the workstation`, which Task 5 replaces with what it measured.

- [ ] **Step 2: Move the power-off's item out of phase 10**

Delete phase 10's paragraph that begins `A power-off of three virtual members takes about 160 seconds` with its one item. Its last three sentences, on the last member's 35 seconds and Incus's role handover, go to section 6.3 after `A virtual member goes off within about a minute, section 14`, still marked unconfirmed.

- [ ] **Step 3: Section 5.6 says what a probe is**

Under "Steps", after the paragraph on a step without `Done`:

> A step can carry a probe, a question its `Do`'s module asks the cluster directly, a dial of one address for one. The runtime then asks the probe where it would ask `Done`, before the step and after `Do` at once and then every 2 seconds, and observes nothing for the step. `Done` still says how the step stands on the model a plan is listed from. A probe is for a step whose `Done` reads one thing that the rest of an observation would wait long for, as a member that is off makes every other read of it run into a timeout.

Under "Waits", a last item:

> - **A wait can carry a probe in place of its check,** asked every 2 seconds. Its timeout prints the diagnosis of the run's earlier model, section 5.5, since the wait observed none.

- [ ] **Step 4: Section 6.3 says how the power-off asks**

In "`virga cluster poweroff`" steps 4 and 5 get one sentence each: the step's probe dials the member's own address, and the wait's dials every member's at once. After the paragraph `The steps and the last wait go by one rule` add:

> Neither observes the cluster. A member that is off makes an observation wait out a timeout for each read of it, on its main listener, on its fallback listener and through the other members, and once two of three are off the last member's Incus answers the cluster's lists with a 503 after 10 and 20 seconds. The postcondition is the one observation of the whole cluster.

- [ ] **Step 5: Section 13 has what was found**

From "What was found and isn't built" above, in the section's own form:

- Replace the item `Layers shared between the tests of one run`. The new one keeps its two questions and answers them: why the keys differ, the table of the 13 builds and why 11 stay, that the ceiling is the same for a clone and for a shared environment, about 3 minutes, and what each way costs.
- `Two environments at once` gains: when it is built it is a flag that is off by default, since not every machine has the memory for it.
- A new item, `A first re-ask of Done after 2 seconds`, with its numbers and the one wait.
- A new item, `Observations while a member is down`, with the routes, the seconds of each, the tests that pay and the two sums with their caveat.

Nothing about an environment kept across runs goes into SPEC.md.

- [ ] **Step 6: Check and commit**

Run: `just check`
Expected: exit 0

```bash
git add docs/SPEC.md
git commit -m "docs: Add phase 9c, faster system tests"
```

---

### Task 2: `plan` has probes

**Files:**
- Modify: `plan/plan.go`
- Test: `plan/plan_test.go`

**Interfaces:**
- Produces:
  - `type Probe func(ctx context.Context, a *Action) error`, nil when what it asks holds
  - `Step.Probe Probe`
  - `Wait.Probe Probe`

- [ ] **Step 1: Write the failing test**

```go
func TestValidateProbes(t *testing.T) {
	do := func(context.Context, *plan.Action) error { return nil }
	probe := func(context.Context, *plan.Action) error { return nil }
	holds := func(*model.Cluster) error { return nil }

	for name, c := range map[string]struct {
		build func(p *plan.Plan)
		want  string // "" for a plan that passes
	}{
		"a step with a probe and a Done": {func(p *plan.Plan) { p.Step(plan.Step{Name: "s", Do: do, Done: holds, Probe: probe}) }, ""},
		"a step with a probe alone":      {func(p *plan.Plan) { p.Step(plan.Step{Name: "s", Do: do, Probe: probe}) }, "step s has a probe and no Done"},
		"a wait with a probe alone":      {func(p *plan.Plan) { p.Wait(plan.Wait{Name: "w", Probe: probe, Deadline: time.Second}) }, ""},
		"a wait with both":               {func(p *plan.Plan) { p.Wait(plan.Wait{Name: "w", Check: holds, Probe: probe, Deadline: time.Second}) }, "wait w has a check and a probe"},
		"a wait with neither":            {func(p *plan.Plan) { p.Wait(plan.Wait{Name: "w", Deadline: time.Second}) }, "wait w has no check"},
	} {
		p := plan.New(nil)
		c.build(p)

		err := p.Validate()
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: Validate() = %v, want %q", name, err, c.want)
		}
	}
}
```

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./plan/ -run TestValidateProbes`
Expected: FAIL, `unknown field Probe`

- [ ] **Step 3: Add `Probe`, the two fields and their validation to `plan/plan.go`**

The fields' comments say when the run asks each, as section 5.6 does. `Wait.validate` accepts a probe in place of a check.

- [ ] **Step 4: Run the package's tests**

Run: `go test ./plan/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add plan/
git commit -m "plan: Let a step and a wait carry a probe"
```

---

### Task 3: The runtime asks a probe in place of an observation

**Files:**
- Modify: `runtime/wait.go` (`poll`, `held`), `runtime/operate.go` (`step`, `took`), `runtime/export_test.go` (`SetInterval`)
- Test: `runtime/operate_test.go`, `runtime/wait_test.go`

**Interfaces:**
- Consumes: `plan.Probe`, `Step.Probe`, `Wait.Probe` from Task 2
- Produces: no new exported name. `var probeInterval = 2 * time.Second` beside `interval`, and `SetInterval` shortens both.

- [ ] **Step 1: Write the failing tests**

In `runtime/operate_test.go`, with the file's `world`. `probed` is new there:

```go
// probed is a probe that holds once the world has key, counting how often it was asked.
func (w *world) probed(key string, asked *atomic.Int32) plan.Probe {
	return func(context.Context, *plan.Action) error {
		asked.Add(1)

		if !w.has(key) {
			return fmt.Errorf("the world lacks %s", key)
		}

		return nil
	}
}

func TestAStepWithAProbeObservesNothing(t *testing.T) {
	w := newWorld()

	var asked atomic.Int32

	out, r, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a"), Probe: w.probed("a", &asked)})
		p.Step(plan.Step{Name: "b", Do: w.set("b"), Done: is("b"), Probe: w.probed("b", &asked)})
	})
	// One observation, the plan's. Each probe was asked before its Do and after it.
	if err != nil || w.observed() != 1 || asked.Load() != 4 || !slices.Equal(lines(out), []string{"step a: done", "step b: done", done(r)}) {
		t.Fatalf("Operate() = %v after %d observations and %d probes, printing %q, want nil, 1, 4 and both steps done", err, w.observed(), asked.Load(), lines(out))
	}
}

func TestAStepWhoseProbeHoldsIsDoneAlready(t *testing.T) {
	w := newWorld("a")
	ran := false

	var asked atomic.Int32

	out, r, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { ran = true; return nil }, Done: fails("the model is old"), Probe: w.probed("a", &asked)})
	})
	if err != nil || ran || !slices.Equal(lines(out), []string{"step a: done already", done(r)}) {
		t.Fatalf("Operate() = %v with a's Do run %t, printing %q, want nil, no Do and a done already by its probe", err, ran, lines(out))
	}
}

func TestAProbeThatNeverHolds(t *testing.T) {
	w := newWorld()

	var asked atomic.Int32

	_, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: holds, Probe: w.probed("a", &asked), Deadline: 100 * time.Millisecond})
	})
	if err == nil || !strings.Contains(err.Error(), "step a: didn't take effect within 100ms") || !strings.Contains(err.Error(), "the world lacks a") || asked.Load() < 3 {
		t.Fatalf("Operate() = %v after %d probes, want a not in effect with its probe's report, asked more than twice", err, asked.Load())
	}
}

func TestAnInterruptEndsAProbedStep(t *testing.T) {
	w := newWorld()
	ctx, cancel := context.WithCancel(t.Context())

	r, out := start(t, runtime.Options{Target: lab(), Modules: []module.Module{worldModule{w: w}}})
	runtime.SetInterval(t, 10*time.Millisecond)

	asked := 0

	err := r.Operate(ctx, runtime.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: holds, Deadline: time.Minute,
			Probe: func(context.Context, *plan.Action) error {
				asked++
				if asked == 2 {
					cancel()
				}

				return errors.New("not yet")
			}})
	})})
	if !errors.Is(err, context.Canceled) || asked != 2 || slices.Contains(lines(out), "step a: done") {
		t.Fatalf("Operate() = %v after %d probes, printing %q, want the context's error at the second and a not done", err, asked, lines(out))
	}
}
```

The probe's second ask is the first after `Do`, so the interrupt lands in the polling.

In `runtime/wait_test.go`, in the style of `TestWaitHolds`:

```go
func TestAWaitWithAProbeObservesNothing(t *testing.T) {
	w := newWorld()
	r, out := start(t, runtime.Options{Target: lab(), Modules: []module.Module{worldModule{w: w}}})
	runtime.SetInterval(t, 10*time.Millisecond)

	asked := 0
	err := r.Wait(t.Context(), plan.Wait{Name: "w", Deadline: time.Second, Probe: func(context.Context, *plan.Action) error {
		asked++
		if asked < 3 {
			return fmt.Errorf("asked %d times", asked)
		}

		return nil
	}})
	if err != nil || w.observed() != 0 || asked != 3 || !slices.Equal(lines(out), []string{"wait w: waiting: asked 1 times", "wait w: waiting: asked 2 times", "wait w: done"}) {
		t.Fatalf("Wait() = %v after %d observations and %d probes, printing %q", err, w.observed(), asked, lines(out))
	}
}
```

Take the exact form of a wait's lines from `TestWaitPrintsChanges`.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./runtime/ -run 'Probe'`
Expected: FAIL. `TestAStepWithAProbeObservesNothing` reports 3 observations and 0 probes, since the runtime still asks `Done`.

- [ ] **Step 3: `poll` takes what it asks**

`func (r *Run) poll(ctx context.Context, every, deadline time.Duration, ask func(context.Context) (*model.Cluster, error)) iter.Seq2[*model.Cluster, error]`

Its loop is today's with `ask` where it observes and checks, and `every` where it has `interval`. Two callers build `ask`: one that observes and evaluates a check, `interval` apart, and one that asks a probe with `r.action(ctx, kind, name)` and yields no model, `probeInterval` apart. A probe that the deadline cut short reports `no probe finished within <deadline>`, as an observation does in its words.

- [ ] **Step 4: `held` and `step` use it**

- `held`: a wait with a probe polls it. `last` stays nil, so `diagnosed` falls back to the earlier model as it does today.
- `step`, for a step with a probe:
  1. Ask the probe. nil skips the step, as a `Done` that holds does. An error is "not done" unless the context ended, which ends the step with the context's error.
  2. `Do`, then `o.newest = nil`, and `plan.Final` ends it as today.
  3. `took` polls the probe within the step's deadline, and sets no `o.newest`.
- A step without a probe is untouched.

- [ ] **Step 5: Run the package's tests**

Run: `go test ./runtime/`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add runtime/
git commit -m "runtime: Ask a step's or a wait's probe in place of an observation"
```

---

### Task 4: The power-off asks each member at its own address

**Files:**
- Modify: `cluster/module.go` (`observeNode`), `cluster/poweroff.go` (`asks`, `powerOffStep`, `planPowerOff`)
- Test: `cluster/poweroff_test.go`, `cluster/export_test.go`

**Interfaces:**
- Consumes: `Step.Probe`, `Wait.Probe` from Task 2, the runtime of Task 3
- Produces, all unexported:
  - `func probeNode(ctx context.Context, address string) Node`, the dial of `observeNode` alone: `Answers`, or `Unread` and `Unresolved`
  - `func (a asks) offNow(c *model.Cluster, member string) plan.Probe`
  - `func (a asks) allOffNow(c *model.Cluster, members []string) plan.Probe`, every member dialled at once, the failures joined in the members' order
  - `func offNode(member, address string, n Node, asked bool) error`, the one rule both the checks and the probes go by, Step 3

- [ ] **Step 1: Write the failing tests**

In `cluster/poweroff_test.go`, with the file's `named`:

```go
func TestPowerOffObservesNoClusterBetweenItsMembers(t *testing.T) {
	h := newNamed(t, 3)
	seen := make([]int, 3) // what each node had seen when node-1 was asked

	h.poweredOff["node-1"] = func() (int, any) {
		for i, node := range h.nodes {
			seen[i] = len(node.Requests())
		}

		return stops(h.nodes[0])()
	}
	h.poweredOff["node-2"] = stops(h.nodes[1])
	h.poweredOff["node-3"] = stops(h.nodes[2])

	out, id, err := h.powerOff(t, "")
	if err != nil {
		t.Fatalf("Operate() = %v, want nil", err)
	}

	requireNames(t, "lines that say off", saidOff(out), []string{
		"step power off node-1: done", "step power off node-2: done", "step power off node-3: done",
		"wait nothing answers at any member's address: done", "post no member answers: ok", "operation " + id + ": done",
	})

	// Every observation reads each node's GET /1.0.
	for i := 1; i < 3; i++ {
		for _, request := range h.nodes[i].Requests()[seen[i]:] {
			if strings.HasPrefix(request, "GET /1.0") {
				t.Errorf("node-%d was asked %s after node-1 was turned off, want no observation until every member is off", i+1, request)
			}
		}
	}
}

func TestPowerOffOfAMemberThatStaysOn(t *testing.T) {
	h := newNamed(t, 1)
	cluster.SetOffDeadline(t, 200*time.Millisecond)

	_, _, err := h.powerOff(t, "")

	requireFails(t, err, "step power off node-1", "didn't take effect within 200ms", "node-1 still answers at")
}
```

`cluster.SetOffDeadline` goes to `cluster/export_test.go` in the form of `runtime.SetInterval`, if the file has no setter for `offDeadline` yet. If the members of `newNamed` don't come out in the order node-1, node-2, node-3, take the first of `powerOffOrder` in place of node-1.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./cluster/ -run 'TestPowerOffObservesNoClusterBetweenItsMembers|TestPowerOffOfAMemberThatStaysOn'`
Expected: the first FAILS on `GET /1.0` requests to node-2 and node-3. The second may pass already, and then holds the message through the change.

- [ ] **Step 3: `probeNode`, and one rule for a model's node and a dialled one**

`observeNode` calls `probeNode` and asks Incus only when it answers. The decision of `asks.off` and `asks.silent`, with `Off`'s, moves to one function of a `Node`, so the checks on a model and the probes on a dial can't drift apart:

```go
// offNode is why the node isn't off as n reads it, nil when it is. asked says that this run sent it the request.
func offNode(member, address string, n Node, asked bool) error
```

`offNow` fails with `<member> hasn't been asked to power off` before it dials, as `off` does before it reads the model. It dials `c.Nodes[member].Address`.

- [ ] **Step 4: The plan uses the probes**

`powerOffStep` gets `Probe: asked.offNow(c, member)` and keeps its `Done`. The last wait gets `Probe: asked.allOffNow(c, members)` and no `Check`. The postcondition is unchanged.

- [ ] **Step 5: Run the module's tests**

Run: `go test ./cluster/`
Expected: PASS, the power-off's existing tests unchanged: `TestPowerOffPlan`, `TestPowerOffGatesOnResume`, `TestAMemberNeverAskedIsNotOff`, `TestPowerOffEndsWhenTheNamesStopResolving`, `TestResumePowerOffWithoutTheNames`, `TestResumePowerOffAsksAMemberThatDoesNotAnswer`, `TestPowerOffByHand`. A test that has to change to pass stops the task.

- [ ] **Step 6: Check and commit**

Run: `just check && just test`
Expected: exit 0

```bash
git add cluster/
git commit -m "cluster: Ask a member that was turned off at its own address alone"
```

---

### Task 5: One run proves it

**Files:**
- Modify: `docs/SPEC.md` sections 6.3, 10.2 and 14

- [ ] **Step 1: The quick checks**

Run: `just check && just test`
Expected: exit 0

- [ ] **Step 2: Run the system tests once**

```bash
mkdir -p "$TMPDIR/virga-9c" && date -u +%Y%m%d-%H%M%S > "$TMPDIR/virga-9c/started"
just system > "$TMPDIR/virga-9c/system.log" 2>&1; echo "exit $?"
grep -E '^(--- FAIL|FAIL|ok )' "$TMPDIR/virga-9c/system.log"
```

Expected: `exit 0` and one `ok  hosaka.cc/virga/test/system` line with the run's seconds. It takes the machine for more than an hour. A failure is debugged with `superpowers:systematic-debugging` on the failed test alone, `just system -run <Test>`, and the whole suite is run again only once, at the end.

- [ ] **Step 3: Read what the run did**

The run's logs are the directories under `/tmp/virga-system/state/virga/runs/` named at or after the time in `started`. From them:

| Reading | How | Expected |
|---|---|---|
| builds of `installed` | lines `layer installed: building` | 8, as before |
| builds of `clustered` | lines `layer clustered: building` | 5, as before |
| each power-off | from a log's first `POST .*/system/:poweroff` to its `post no member answers: ok` | about 80 seconds, none over 120 |
| a member's step that isn't the last | from its `POST` to its `step power off <member>: done` | under 20 seconds |
| remedies | lines with `remedy ` | 0 |
| the whole run | the `ok` line | about 4400 seconds |

**Stop and report, changing nothing,** when a remedy ran, when a step of a member that isn't the last took over 60 seconds, or when the run took over 80 minutes. Each means the members' quicker succession costs something the trace didn't show.

- [ ] **Step 4: Write the numbers into SPEC.md**

- Section 10.2: `just system takes 84 to 88 minutes on the development workstation` becomes the measured time. The CI runner's 112 minutes stay and are marked as measured before this stage.
- Section 10.2: the durations it gives for `TestLayers`, `TestLoseANode`, `TestUpdate` and `TestAdapter`, as the run had them.
- Section 6.3 and phase 4's entry in section 14: how long a power-off of three virtual members takes now.
- Section 14, phase 9c, **Proven by:** the commit, the run's seconds and its number of tests, the builds counted, the power-offs' range and the remedies. No date.

- [ ] **Step 5: Check and commit**

Run: `just check`
Expected: exit 0

```bash
git add docs/SPEC.md
git commit -m "docs: Give phase 9c's run and the new durations"
```
