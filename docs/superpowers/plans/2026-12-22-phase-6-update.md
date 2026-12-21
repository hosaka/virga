# Phase 6: Update Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A virtual cluster installed from the previous stable release is brought to the current one by `virga incusos update`, staged first and then rolled one member at a time with evacuate and restore, detached and waited for in pieces, with a probe's marker intact and a test module's hooks called at every hook point.

**Architecture:** `incusos` becomes an owner of operations: `reboot`, one member's evacuate, reboot and restore, and `update`, a stage per member and then the reboot's entries once per member in an order its hooks can constrain. A plan is a pure function of the model, so the observer gains what the plan decides from: what the provider offers and when each node booted. `plan` gets the order among members. The engine offers a release to an environment, the mirror serving the target's index and each node moved to `stable`. `runtime` hands a confirmed record over for `--detach`, `cli` starts the same binary again to resume it, and `runtime` waits on a record for `virga operation wait`. Three fixes the update needs come first: the toolchain, the probe's exec and the power-on's model.

**Tech Stack:** Go 1.26.12, `github.com/lxc/incus/v7` (`client`, `shared/api`), `github.com/lxc/incus-os/incus-osd/api` and `api/images`, `github.com/spf13/cobra`, `os/exec` and `syscall` for the detached process. No new dependency.

**Spec:** `docs/SPEC.md` section 14 "Phase 6: update", which draws on sections 5.3 "The mirror" and "Updating in a test", 5.6 "Order among members", "Steps", "The operation record" and "Detached operations", 5.8 "Stopping and starting", 6.1 "Taking part in another module's operation", 6.2 "Reaching a node's IncusOS API", "What IncusOS does on an update", "`virga incusos update`" and "`virga incusos reboot <member>`", 9, 10.1 "The probe", 10.2 and 15.2. Read those before a task. Where this plan and the spec differ, the spec is right, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`. Package names are the ones in SPEC 5.1. This phase adds no package.
- Work on the branch `phase-6-update`, never on `main`.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. This phase adds none.
- **Name the remote in every incus command,** `virga:` for test machines. This workstation's default remote is a production cluster.
- **Nothing of this phase is run against a real cluster.** No command with `--cluster`, by an executor or by anyone on the executor's behalf, never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. What a real cluster would meet is proven on the fakes of `internal/fake`.
- The engine imports no module. `incusos` and `cluster` are imported by `cmd/virga`, by each other's public parts and by `test/` only. `cluster` imports `incusos`, never the other way. A module never imports cobra. `test/lint/engine-imports-no-module.sh` enforces it.
- Operations and observers never use the incus-agent, SPEC 7.2.
- A plan is a pure function of the model and the arguments, SPEC 5.6. Nothing a plan function does reads a clock, a file or the network.
- A gate has to pass on what its own operation already did, so a resume isn't refused by its own first run. Where the live model can't tell, a gate reads `Plan.Began`.
- A step's `Do` marks an error the cluster answered with `plan.Final`. Any other error is left to `Done`.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed. `virga operation wait` adds 3, decision 9.
- Exact values from the spec and upstream: `POST /1.0/system/update/:check`, `POST /1.0/system/:reboot`, `PUT /1.0/system/update`, `PUT /1.0/system/provider`, `POST /1.0/cluster/members/<member>/state` with `action` `evacuate` or `restore`, the channel `stable`, the pin `virga-pinned`. incus-osd's last status of a check is `OS update check completed` or `<os> has been updated to version <version>`, and a failed one starts with `Failed to`, `internal/update/update.go` at `f64ffc4`.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `tests:` for `test/`, `tools:` for `mise.toml` and `justfile`, `go.mod:` for `go.mod` and `go.sum`, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit a package before the tests of another package that use it.
- Unit tests only where logic is pure, a fake HTTP server is enough, or a temporary directory is. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`. Keep Bash output small: `go test` through `grep -E '^(FAIL|ok|---)'`, system tests in the background with their log in a file.

## Decisions this plan makes

The spec leaves these open, or says something the code can't do as written. Task 12 records each in SPEC.md.

1. **The plan's target comes from the model.** On a virtual cluster the incusos observer reads the signed index its nodes' `images` provider names, the environment's mirror on the host's bridge, and keeps `Offers`: per `server_url` and channel, the newest release that carries the channel, `""` when none does, or why the index couldn't be read. A real cluster's observation reads no index: its status and its power waits must not fetch upstream's, and after a power cut there may be no internet yet. The target is, in order: the release every member has staged, when at least one doesn't run it yet. Else the offer's release. A channel no release carries refuses the update. Anything else leaves the target unknown, a real cluster, a provider that isn't `images`, an index that can't be read: the update is refused unless `--stage-only`, which then checks every member and waits for each check to finish. A second `virga incusos update` rolls what the first staged.
2. **A reboot is told by the boot's time.** A node's part gains `Booted`, the read's time less the node's uptime. The reboot step is done once the node's `Booted` is more than a minute after the one the plan's model has. Uptime alone can't tell, since it passes the planned value again minutes after the reboot.
3. **The check step has a `Done`:** the member has staged the target, or its last check started after the plan's model was read and didn't fail. A resume after a failed check then checks again. The wait after it fails at once, as `model.WontRecover`, on a check that failed and on one that finished without staging the target.
4. **A stage that was interrupted shows in the model too.** The update's first gate passes a `Blocked` member when an earlier run began a check, `Plan.Began`, or when some member has staged a release it doesn't run. An update abandoned mid-stage can then be started again.
5. **A member is reached through `Blocked` members too.** The client's second route went through `Online` members only, and while a stage runs every member behind is `Blocked`.
6. **An unread real node keeps the fallback address the earlier model had.** This settles the third question of section 14: the route has to outlast such an observation when no other node reports the same port, and keeping the address costs one field.
7. **The cluster module takes part in the reboot.** `incusos` can't read the instance list, since `cluster` imports it. `cluster` implements `incusos.Rebooter` and adds a gate that the instances were read, the postcondition that what ran on the member runs again, and the notes on what the evacuation does to the member's instances. Each instance evacuates as its own `cluster.evacuate` says. Incus's `auto` counts a root disk as always movable, `CanMigrate` in `internal/server/device/disk.go` at 7.8.0, so an instance whose root is on a local pool is copied to another member and copied back by the restore. It stops an instance only for a device that can't move, and on a real cluster those are the per-member ones: host-path disks, block devices, USB, GPUs. An instance gains one field, `FixedBy`, the devices that keep it on its member by that rule, from the devices and the volumes its lists already fetch. The notes are then firm: the instances the evacuation stops, by their setting or by a device, the ones it moves with a copy of their data on a local pool, and the ones it moves with nothing to copy.
8. **`--detach` plans and asks in the foreground, then hands the record over.** The run observes, evaluates the gates, prints the plan, asks for the confirmation on a real cluster and writes the record, as any run does. Then, in place of carrying the plan out, it leaves the record held by no process, releases the environment's lock and starts the same binary as `virga operation resume <id> --yes`, in a session of its own, with `VIRGA_DETACHED=1` and its stdout and stderr in `detached.stdout` and `detached.stderr` of the run's directory. The `--yes` passes on the confirmation that was just given for that record and those arguments. The parent returns once the record has the child's run, and prints `operation <id>: detached, virga operation wait <id> waits for it`. So `--detach` needs no `--yes`, a refusal comes from the foreground with exit code 2 and no record, and `virga operation resume <id> --detach` works the same way. A child that ends before it took the record fails the command with exit code 1: the parent relays both files and says the operation is unfinished. `--detach` with `--dry-run` is a usage error, and an operation a command carries out can't detach, since it keeps no record.
9. **`virga operation wait` exits 3 while the operation still runs.** 0 done, 1 ended unfinished or abandoned, 2 no such record, 3 the timeout passed. A script can then loop on 3, and `wait && next` can't mistake a timeout for done. A record whose holder is gone has ended. One held on another host counts as running.
10. **`install.Offer` and `c.Offer(t, release)`.** The engine's offer ensures the release in the store, refuses one that isn't the newest on `stable` in its stored index, starts the mirror on the environment's bridge and gives each node that isn't lost the mirror's `server_url` and the channel `stable`. The provider's URL changes too, because the mirror listens on a free port each time. The harness call keeps the mirror until the test that called `harness.Start` ends.
11. **The order among members** is `plan.Order(preferred, constraints)`. The update prefers members that don't vote first, then the voters, the database leader last, each group by name. A constraint that names a member the cluster lacks is passed over.
12. **The probe's process ends its output with `probe: ok`.** An exec whose output lacks the line was cut short, and says so in place of a marker that differs.
13. **Update and reboot refuse a cluster with LINSTOR.** Until the linstor module has its parts in both, nothing waits for `Synced` between two members' reboots. Both operations have the gate `no node runs incus-linstor`, on the applications the incusos part reads, and its refusal names the linstor module as what is missing. Phase 10 lifts it.

Left for later, each with a home that Task 12 writes into SPEC 14:

- An environment's `user.virga.release` stays the release it was installed from after an update, so `virga env reinstall` would install the old one. Phase 8, which chooses the releases a test runs on.
- The update reads what its provider offers once per run, on a real cluster as on a virtual one, and no other observation reads an index. Phase 7, the first with operations on a real cluster. Until then a virtual cluster's index is read on every observation and a real cluster's update has no target, so it stages only.
- LINSTOR's parts in update and reboot, which lift decision 13's gate. Phase 10, whose entry gets the "until then" line.

## Review Focus

- **A detached operation whose process is refused or dies before it takes the record.** The command fails with exit code 1, relays what the process printed and says the operation is unfinished and how to go on, never `detached`. Task 10's `TestDetachWhoseChildIsRefused`.
- **`virga operation wait` on an operation whose process died.** It returns at once with exit code 1, never waiting out the timeout. Task 10's `TestWaitOnAnOperationWhoseProcessIsGone`.
- **A check that finishes and stages nothing,** as when the channel's newest is older than what a member runs. The stage wait fails at once and names what the provider gave, not after 30 minutes. Task 8's `TestStageWaitGivesUpWhenTheCheckStagedNothing`.
- **A member left `Evacuated` by a reboot that was abandoned.** `virga incusos reboot <member>` finishes it, its evacuate step shown done already, and the update's gate names that command. Task 7's `TestRebootOfAnEvacuatedMember`, Task 8's `TestUpdateGates`.
- **A probe checked while its member is down.** The check fails within the exec's deadline and names the member, never as a marker that differs. Task 2's `TestExecFailsWithinItsDeadline`.

---

### Task 1: The Go toolchain

**Files:**
- Modify: `mise.toml`, `go.mod`

- [ ] **Step 1: See the finding**

Run: `just check 2>&1 | grep -iE 'vulnerab|GO-20|failed'`
Expected: govulncheck's `net/http` findings and `failed: test/lint/govulncheck.sh`. If it reports none, go on: the move is what section 14 asks either way.

- [ ] **Step 2: Set `go = "1.26.12"` in `mise.toml`, run `mise install`**

Run: `go version`
Expected: `go version go1.26.12 linux/amd64`

- [ ] **Step 3: Check and commit**

Run: `just check 2>&1 | tail -3 && just test 2>&1 | grep -E '^(FAIL|ok)' | grep -c FAIL`
Expected: no `failed:` line, and `0`.

```bash
git add mise.toml && git commit -m "tools: Move the Go toolchain to 1.26.12"
```

- [ ] **Step 4: Set `go 1.26.12` in `go.mod`, run `go mod tidy`, check and commit**

```bash
git add go.mod go.sum && git commit -m "go.mod: Require Go 1.26.12"
```

### Task 2: The probe's exec gets a deadline and a whole output

**Files:**
- Modify: `harness/probe/probe.go` (`exec`), `harness/probe/main.go` (`done`)
- Test: `harness/probe/main_test.go`, `harness/probe/probe_test.go` (new, `package probe`)

**Interfaces:**
- Produces: `var execDeadline = 30 * time.Second`, `const trailer = "\nprobe: ok\n"`, `func whole(stdout string) (string, error)`. Nothing outside the package changes.

- [ ] **Step 1: Write the failing tests**

```go
func TestExecFailsWithinItsDeadline(t *testing.T) {
	// A fake.Node that answers GET /1.0 and whose POST /1.0/instances/virga-probe-node-1/exec
	// blocks until the request's context ends. execDeadline is 200ms for the test.
	p := &Probe{Node: "node-1", Instance: "virga-probe-node-1", target: target, url: node.URL()}
	start := time.Now()
	_, err := p.exec(t.Context(), "read", marker)
	// want: err != nil, it contains "node-1" and "no answer within 200ms", and time.Since(start) < 5*time.Second
}

func TestWholeRefusesOutputCutShort(t *testing.T) {
	// whole("abc"+trailer) == "abc", nil
	// whole("ab") errors, and the error contains "cut short after 2 bytes"
	// whole("") errors the same way with 0 bytes
}
```

Change `TestWriteAndRead` to expect `read` to print the text followed by `trailer`, and `write` to print `trailer` alone. The target is a `module.Target` with `Insecure` set and `fake.ClientCertificate`'s pair, as `runtime`'s tests build theirs.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./harness/probe/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, `whole` and `execDeadline` undefined.

- [ ] **Step 3: Implement**

`done` prints `trailer` when its mode ended without an error. `exec` puts one `context.WithTimeout(ctx, execDeadline)` around the connection, the operation's wait and the data stream. When that context's deadline passed, the error is `exec <command> on <node>: no answer within <execDeadline>`. An exit code of 0 goes through `whole`, whose error is wrapped the same way. A caller's own cancelled context still returns its `ctx.Err()`.

- [ ] **Step 4: Run the tests, then commit**

Run: `go test ./harness/probe/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: `ok`

```bash
git add harness/probe && git commit -m "harness/probe: Give an exec a deadline and check its output is whole"
```

### Task 3: The power-on plans from the model its gates held on

**Files:**
- Modify: `runtime/wait.go` (`Wait`), `runtime/power.go` (`powerOn`), `runtime/export_test.go`
- Test: `runtime/power_test.go`

**Interfaces:**
- Produces: `func (r *Run) held(ctx context.Context, w plan.Wait) (*model.Cluster, error)`, the model the check held on. `Wait` is `held` without the model. `func (r *Run) operateOnceGatesHold(ctx context.Context, q Request, deadline time.Duration) error`, exported to tests as `OperateOnceGatesHold`.

- [ ] **Step 1: Write the failing test**

```go
func TestPowerOnPlansFromTheModelItsGatesHeldOn(t *testing.T) {
	// A module whose part says "listed" on its 1st, 3rd, 5th observation and not on the others.
	// The intent has the gate "the list was read", which holds only on "listed", and one step without a Done.
	// runtime.SetInterval(t, 10*time.Millisecond)
	err := r.OperateOnceGatesHold(t.Context(), runtime.Request{Name: "test.op", Intent: gated}, time.Second)
	// want: nil, and the step ran once
}
```

- [ ] **Step 2: Run it and see it fail**

Run: `go test ./runtime/ -run TestPowerOnPlansFromTheModel 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, `OperateOnceGatesHold` undefined.

- [ ] **Step 3: Implement**

`held` is today's `Wait` returning the model of the iteration whose report was nil. `operateOnceGatesHold` waits `the gates of <q.Name> hold` with `gatesHold`, sets `q.Observed` to the model `held` gives and calls `Operate`. `powerOn` builds the request and calls it, wrapping a timeout with `stuck` as now.

- [ ] **Step 4: Run the package's tests, then commit**

Run: `go test ./runtime/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: `ok`

```bash
git add runtime && git commit -m "runtime: Power on from the model the gates held on"
```

### Task 4: The order among members

**Files:**
- Create: `plan/order.go`
- Test: `plan/order_test.go`

**Interfaces:**
- Produces:

```go
// Before says that member First comes before member Then where an operation works through the members one by one.
type Before struct {
	First, Then string
	Why         string // "node-3 runs the controller"
}

// Order is preferred sorted so every constraint holds, taking at each place the first of preferred whose predecessors are placed.
func Order(preferred []string, constraints []Before) ([]string, error)
```

- [ ] **Step 1: Write the failing tests**

```go
func TestOrder(t *testing.T) {
	// no constraint:                       [a b c]                  -> [a b c]
	// {c before a}:                        [a b c]                  -> [b c a]
	// {c before b}, {b before a}:          [a b c]                  -> [c b a]
	// {z before a}, {a before z}:          [a b c]                  -> [a b c], a member preferred lacks is passed over
	// the same constraint twice:           [a b], {b before a} x2   -> [b a]
}

func TestOrderRefusesContradictions(t *testing.T) {
	_, err := plan.Order([]string{"a", "b", "c"}, []plan.Before{
		{First: "a", Then: "b", Why: "x"}, {First: "b", Then: "a", Why: "y"},
	})
	// want: "the order among members can't hold: a before b (x), b before a (y)"
	// {a before a, Why: "z"} alone errors too, naming "a before a (z)"
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./plan/ -run TestOrder 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, `plan.Order` undefined.

- [ ] **Step 3: Implement `Order` in `plan/order.go`**

It is `module.Order`'s loop over members. When no member is ready, the error lists the constraints among the members not yet placed, in the order they were given.

- [ ] **Step 4: Run the tests, then commit**

```bash
git add plan && git commit -m "plan: Add the order among members"
```

### Task 5: Offering a release to an environment

**Files:**
- Modify: `release/index.go`, `release/store.go` (`Fetch`), `install/api.go`, `harness/harness.go`
- Create: `install/offer.go`, `internal/fake/index.go`
- Test: `release/index_test.go`, `install/api_test.go`, `install/offer_test.go`

**Interfaces:**
- Produces:

```go
// package release
const StableChannel = "stable" // was stableChannel
func (i *Index) Newest(channel string) (string, bool)   // the first entry in index order that carries channel
func ReadIndex(ctx context.Context, client *http.Client, serverURL string) (*Index, error) // GET <serverURL>/index.sjson, nil is http.DefaultClient

// package fake
func SignedIndex(t testing.TB, idx images.Index) []byte // moved from release's tests, which now call it

// package install
func Offer(ctx context.Context, e *env.Env, o Options, version string) (*release.Mirror, error)
func checkNewest(idx *release.Index, version string) error
func (a *nodeAPI) offer(ctx context.Context, serverURL, channel string) error

// package harness
func (c *Cluster) Offer(t testing.TB, version string)
```

- [ ] **Step 1: Write the failing tests**

```go
// release/index_test.go, on threeReleases()
func TestNewest(t *testing.T) {
	// Newest("stable") is the first version in index order whose channels have stable, true
	// Newest("virga-pinned") is "", false
}

func TestReadIndex(t *testing.T) {
	// against the fake upstream: ReadIndex(ctx, nil, upstream.URL) parses, and its Signed is the body served
	// a 404 is an error that names the URL
}

// install/api_test.go
func TestOfferPutsTheProviderAndTheChannel(t *testing.T) {
	// The node serves GET /1.0/system/provider {config: {name: "images", config: {server_url: "http://old/os"}}}
	// and GET /1.0/system/update {config: {auto_reboot: false, channel: "virga-pinned", check_frequency: "never"}}.
	err := a.offer(ctx, "http://10.0.0.1:4000/os", "stable")
	// want: the PUT body of /os/1.0/system/provider has name images and server_url http://10.0.0.1:4000/os,
	// the PUT body of /os/1.0/system/update has channel stable, check_frequency never and auto_reboot false
}

// install/offer_test.go
func TestCheckNewest(t *testing.T) {
	// the newest stable of the index: nil
	// an older stable one: "release <old> isn't the newest stable release in its stored index, <new> is, so no node would take it"
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./release/ ./install/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL on the names above.

- [ ] **Step 3: Implement the release and fake parts, run, commit**

`Stable` stays and `Fetch` reads through `ReadIndex`, with the store's client.

```bash
git add release internal/fake && git commit -m "release: Read an index from any server and name a channel's newest"
```

- [ ] **Step 4: Implement `install.Offer`**

In order: `o.Store.Ensure(ctx, version)`, `checkNewest`, `release.StartMirror(ctx, o.Store, version, e.Gateway().String())`, then for each node of the topology that isn't in `e.Lost()`, a `nodeAPI` as `installNode` makes one and `offer(ctx, mirror.URL(), release.StableChannel)`. Each node gets a line on `o.Log`: `offer <node>: takes <version> from <url> on channel stable`. An error closes the mirror. `offer` reads each document, changes the one value and puts it back, so what it doesn't set stays.

- [ ] **Step 5: Run, commit**

```bash
git add install && git commit -m "install: Offer a release to an environment's nodes"
```

- [ ] **Step 6: Implement `c.Offer`**

It calls `install.Offer` with `context.WithoutCancel(t.Context())` and the cluster's store, log and transport, fails the test through `c.fail`, keeps the mirror in the cluster and says `release <version>: offered to every node on channel stable`. `harness.Start` registers one cleanup on its own `t` that closes every mirror kept, so a mirror offered in a subtest outlives it.

- [ ] **Step 7: Check and commit**

Run: `just check 2>&1 | tail -3 && go test ./harness/ 2>&1 | grep -E '^(FAIL|ok)'`

```bash
git add harness && git commit -m "harness: Add Offer"
```

### Task 6: The incusos part gains the offer, the boot's time and two routes

**Files:**
- Modify: `incusos/state.go`, `incusos/module.go` (`Observe`, `endpoint`, `readNode`), `incusos/power.go`
- Create: `incusos/offer.go`
- Test: `incusos/module_test.go`

**Interfaces:**
- Consumes: `release.ReadIndex`, `(*release.Index).Newest`, `fake.SignedIndex` from Task 5.
- Produces:

```go
// in State
Offers []Offer `json:"offers"` // what each images provider offers, by server URL, then channel

// Offer is the newest release an images provider has on a channel.
type Offer struct {
	ServerURL string `json:"server_url"`
	Channel   string `json:"channel"`
	Release   string `json:"release"`          // "" when no release carries the channel
	Unread    string `json:"unread,omitempty"` // why the index couldn't be read
}

// in Node
Booted time.Time `json:"booted"` // when it booted: the read's time less its uptime, to the second, UTC

// Staged is the release node boots next: the one it staged, else the one it runs. "" when it wasn't read.
func Staged(c *model.Cluster, node string) string
```

- [ ] **Step 1: Write the failing tests**

```go
func TestObserveReadsTheOffer(t *testing.T) {
	// An httptest server serves /os/index.sjson, fake.SignedIndex of three releases, the newest stable "202612192303".
	// On a virtual target, two nodes name it as server_url, one on channel stable and one on virga-pinned.
	// want: Offers == [{url, "stable", "202612192303", ""}, {url, "virga-pinned", "", ""}]
	// With the server closed: one Offer per channel with Release "" and an Unread that isn't empty.
	// A node whose provider is "operations-center" adds no Offer.
	// On a real target with the same two nodes: Offers is empty, and the server got no request.
}

func TestObserveBooted(t *testing.T) {
	// GET /1.0 says uptime 100. want: Booted within 5 seconds of time.Now().Add(-100 * time.Second)
}

func TestObserveThroughABlockedMember(t *testing.T) {
	// As TestObserveThroughMember, with the other member's status Blocked.
	// want: the node is read by RouteMember
}

func TestAnUnreadNodeKeepsItsFallbackAddress(t *testing.T) {
	// A real target of two nodes whose listeners are on different ports.
	// 1st observation: node-1 is read, its Fallback.Address ":<port>".
	// 2nd, with Earlier the 1st: every route to node-1 is down. want: node-1 Unread, Fallback.Address still ":<port>"
	// 3rd, with Earlier the 2nd: only node-1's listener answers. want: node-1 read by RouteFallback
}

func TestStaged(t *testing.T) {
	// next "" -> the release it runs. next "B" on a node that runs "A" -> "B". an unread node -> ""
}
```

Add `Offers` and `Booted` to what `TestPartRoundTrips` round-trips.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./incusos/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL on the fields and `Staged`.

- [ ] **Step 3: Implement the two routes, run their two tests, commit**

- `endpoint` takes `Via` from the other members whose status is `Online` or `Blocked`.
- On a real target, after `readByReportedPorts`, a node still unread takes `Fallback.Address` from `t.Earlier`'s part when that has one. `fallbackPort` reads it from there unchanged.

Run: `go test ./incusos/ -run 'TestObserveThroughABlockedMember|TestAnUnreadNodeKeepsItsFallbackAddress' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: `ok`. Keep the other new tests out of this commit, in a file not yet added.

```bash
git add incusos/module.go incusos/module_test.go && git commit -m "incusos: Reach a member through Blocked members and keep an unread node's fallback address"
```

- [ ] **Step 4: Implement the offer, the boot's time and `Staged`**

- `readNode` sets `Booted` from `time.Now().UTC()` less the uptime, truncated to the second.
- `readOffers(ctx, t, nodes) []Offer` in `offer.go`, which `Observe` calls on a virtual target only, decision 1: one read per distinct `server_url` and channel among the nodes read whose provider is `images`, each within `module.RequestTimeout`, through a plain `http.Client` whose transport is `t.Wrap` over `http.DefaultTransport` when `Wrap` is set. It presents no client certificate and pins nothing: the index is signed. `Observe` calls it after the nodes are read.

The recorded models in `test/models/` lack the new fields, which load as zero values, SPEC 5.5.

- [ ] **Step 5: Run the tests of every package that reads the part, then commit**

Run: `go test ./incusos/ ./cluster/ ./cli/ ./runtime/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: `ok` four times.

```bash
git add incusos && git commit -m "incusos: Observe what the provider offers and when a node booted"
```

### Task 7: `virga incusos reboot`

**Files:**
- Create: `incusos/reboot.go`, `incusos/member.go`, `incusos/export_test.go`, `cluster/reboot.go`, `cluster/devices.go`
- Modify: `incusos/module.go` (`op.Owner`), `incusos/power.go`, `cluster/state.go` (`Instance`), `cluster/module.go` (`readLists`, `readVolumes`)
- Test: `incusos/reboot_test.go`, `cluster/reboot_test.go`, `cluster/devices_test.go`, `cluster/module_test.go`

**Interfaces:**
- Consumes: `Node.Booted` from Task 6.
- Produces:

```go
// package incusos
type RebootArgs struct {
	Member string `arg:"member" help:"The member to reboot"`
}

// Rebooter is a module that takes part in a member's reboot, the update's as well as virga incusos reboot's.
type Rebooter interface {
	BeforeReboot(p *plan.Plan, c *model.Cluster, a RebootArgs) // before the member is evacuated
	AfterReboot(p *plan.Plan, c *model.Cluster, a RebootArgs)  // once it is back, before it is restored
}

var Reboot *op.Operation[RebootArgs] // Name "reboot", Summary "Reboot one member and bring back what ran on it"

func (Module) Operations() []op.Definition // Reboot, and Update from Task 8

// rebootEntries adds one member's reboot: the hooks, the wait, evacuate, reboot, the wait, the hooks, restore.
func rebootEntries(p *plan.Plan, c *model.Cluster, a RebootArgs)

// RebootNode asks node's IncusOS to reboot the machine, POST /1.0/system/:reboot. In power.go.
func RebootNode(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error

var rebootDeadline = 15 * time.Minute // each of the reboot's steps and waits, which tests shorten
const bootMargin = time.Minute

// package cluster
var _ incusos.Rebooter = Module{}

// in Instance
FixedBy []string `json:"fixed_by"` // the devices that keep it on its member when it evacuates by auto, by name

// fixedBy are the names of the devices that Incus's CanMigrate says can't move, sorted. In devices.go.
func fixedBy(i api.Instance, drivers map[string]Driver, custom map[volumeRef]api.StorageVolume) []string

// volumeRef names a custom volume of a pool that isn't remote.
type volumeRef struct{ pool, project, name string }
```

`fixedBy`'s rule per expanded device, each device's `CanMigrate` in `internal/server/device/` at 7.8.0:

| Device | Moves when |
|---|---|
| `disk` | Its `path` is `/`. Or its `pool` is remote. Or its `source` is `cloud-init:config`, `agent:config`, `tmpfs:` or `tmpfs-overlay:`. Or it is a custom volume on a local pool whose device has `dependent` true or whose volume has `migration.follow_instance` true, unless the instance is a virtual machine with `migration.stateful` true and the volume's content type is `filesystem`. A disk with no `pool`, a host path or a block device, never moves. |
| `nic` | it has a `network` |
| `none`, `tpm` | always |
| any other type, `gpu`, `usb`, `pci`, `unix-char`, `unix-block`, `unix-hotplug`, `proxy`, `infiniband` among them | never |

A custom volume is the one named by the `source` up to its first `/`, on the device's pool, in the instance's project or else in `default`, as Incus's `StorageVolumeProject` has it. One that the lists lack doesn't move. `readVolumes` gives the custom volumes of the pools that aren't remote by `volumeRef`, from the lists it reads already.

The plan's entries, by exact name, for member `<m>`:

| Kind | Name | Holds or is done when |
|---|---|---|
| gate | `<m> is a member and answers` | `<m>` is a member and its node was read. It passes once `p.Began("reboot <m>")`, since a resume may find it down. A member the model lacks: `<m> isn't a member of the cluster`. |
| gate | `every member but <m> is online` | each other member is `Online` |
| gate | `no node runs incus-linstor` | No node that was read has the application `incus-linstor`, decision 13. Its refusal: `<nodes> run incus-linstor, and this Virga has no linstor module to wait for its replicas, so nothing would wait for Synced before the next member goes down`. |
| | the `BeforeReboot` hooks | |
| wait | `every member but <m> is online` | the same check |
| step | `evacuate <m>` | the member's status is `Evacuated` |
| step | `reboot <m>` | the node was read and its `Booted` is after the plan's model's `Booted` plus `bootMargin` |
| wait | `<m> is ready and back in the cluster` | the node was read, is ready, and the member's status is `Online` or `Evacuated` |
| | the `AfterReboot` hooks | |
| step | `restore <m>` | the member's status is `Online` |
| post | `<m> is online` | the same check |

Every step and wait has `rebootDeadline`. `Say` lines: `evacuate <m> through Incus, POST /1.0/cluster/members/<m>/state with action evacuate, each instance moving or stopping as its cluster.evacuate says`, `reboot <m> with POST /1.0/system/:reboot on its IncusOS API, done once it has booted again`, `restore <m> through Incus, action restore, which brings back what the evacuation moved or stopped`.

The cluster module's part: `BeforeReboot` adds the gate `the instances on <m> were read`, `instancesRead`, and the notes below. `AfterReboot` adds the postcondition `what ran on <m> runs again`: each instance the plan's model has `Running` on `<m>` is `Running` in the live model, on any member. Its report names each that isn't, `default/web is Stopped on node-2`, or says the list wasn't read.

The notes, decision 7, on the instances the plan's model has on `<m>`, whatever their status. An instance is in the first row that fits, and a row that names none is left out:

| Instances | Note |
|---|---|
| `cluster.evacuate` is `stop`, `stateful-stop` or `force-stop` | `evacuating <m> stops <refs>, as their cluster.evacuate says, and the restore starts them` |
| `cluster.evacuate` is `auto` or unset, and `FixedBy` names a device | `evacuating <m> stops <ref> (device <names>), ..., which a device keeps on <m>, and the restore starts them` |
| any other whose `FixedBy` names a device | `evacuating <m> may fail on <ref> (device <names>), ..., whose cluster.evacuate asks for a move that a device can't make` |
| any other with a pool that isn't remote | `evacuating <m> moves <ref> (pool <pools>), ... to another member with a copy of their data on a local pool, and the restore copies them back` |
| any other | `evacuating <m> moves <refs>, whose volumes are on remote pools` |
| none on `<m>` | `no instance is on <m>, so evacuating it moves and stops nothing` |
| the list unread | `the cluster's instances weren't read, so what evacuating <m> moves and stops is unknown: <why>` |

- [ ] **Step 1: Write the failing tests**

```go
// incusos/reboot_test.go, package incusos_test, on recorded(t, "clustered.json")
func TestRebootPlan(t *testing.T) {
	// plan.New([]module.Module{incusos.Module{}, cluster.Module{}}), Reboot.With(RebootArgs{Member: "node-2"}).Plan(p, c)
	// gates:   node-2 is a member and answers, every member but node-2 is online, no node runs incus-linstor,
	//          the instances on node-2 were read
	// entries: wait every member but node-2 is online, step evacuate node-2, step reboot node-2,
	//          wait node-2 is ready and back in the cluster, step restore node-2
	// posts:   node-2 is online, what ran on node-2 runs again
	// every gate holds on c, and p.Validate() is nil
}

func TestRebootGates(t *testing.T) {
	// Member "node-9": the first gate fails with "node-9 isn't a member of the cluster"
	// node-3 Offline: the second gate fails and names node-3
	// node-2 unread: the first gate fails, and passes after p.SetBegan([]string{"reboot node-2"})
	// node-1 and node-3 with the application incus-linstor: "no node runs incus-linstor" fails,
	//   and its text has "node-1, node-3 run incus-linstor" and "linstor module"
}

func TestRebooted(t *testing.T) {
	// The reboot step's Done on a live model whose node-2 Booted is the planned one: an error
	// Booted 30 seconds later: an error. Booted 2 minutes later: nil. node-2 unread: an error
}

func TestRebootOfAnEvacuatedMember(t *testing.T) {
	// c with node-2 Evacuated: both gates hold, and the evacuate step's Done holds, so the runtime skips it
}

func TestRebootSteps(t *testing.T) {
	// On fake.NewCluster(t, 3), as cluster's poweroff tests reach their nodes:
	// evacuate's Do posts {"action":"evacuate"} to /1.0/cluster/members/node-2/state and waits for its operation,
	// restore's Do posts {"action":"restore"}, reboot's Do posts to /os/1.0/system/:reboot on node-2.
	// An evacuation whose operation fails is an error that plan.IsFinal marks.
}

// cluster/reboot_test.go
func TestRunsAgain(t *testing.T) {
	// planned: default/web Running on node-2, default/idle Stopped on node-2, default/other Running on node-1
	// live with web Running on node-3: nil. live with web Stopped: "default/web is Stopped on node-2"
	// live without web: an error that names default/web. live with Unread set: an error that says the list wasn't read
}

func TestEvacuationNotes(t *testing.T) {
	// node-2 has default/db with cluster.evacuate stop, default/gone Stopped with force-stop,
	// default/gpu with FixedBy [gpu0], default/nas with cluster.evacuate migrate and FixedBy [share],
	// default/web on the local pool "local" and default/api on the remote pool "linstor".
	// The plan's notes for node-2 are the first five lines of the table, with "stops default/db, default/gone",
	// "stops default/gpu (device gpu0)", "may fail on default/nas (device share)",
	// "moves default/web (pool local)" and "moves default/api".
	// node-3 with no instance: the sixth line. The list unread: the seventh, alone.
}

// cluster/devices_test.go, package cluster
func TestFixedBy(t *testing.T) {
	// One instance per row, on a local pool "local" and a remote pool "linstor":
	// root {disk, path /, pool local}                                   -> none
	// data {disk, path /data, pool linstor, source vol}                 -> none
	// data {disk, path /data, pool local, source vol}                   -> [data]
	// the same, the device with dependent true                          -> none
	// the same, the volume with migration.follow_instance true          -> none
	// the same on a virtual machine with migration.stateful true, a filesystem volume -> [data]
	// data {disk, pool local, source vol/sub}, vol only in project default -> the volume found, [data]
	// data {disk, pool local, source missing}                           -> [data]
	// share {disk, path /mnt, source /srv/share}                        -> [share]
	// blk {disk, source /dev/sdb}                                       -> [blk]
	// ci {disk, source cloud-init:config}, tmp {disk, source tmpfs:, path /tmp} -> none
	// eth0 {nic, network br0}                                           -> none
	// eth0 {nic, nictype bridged, parent br0}                           -> [eth0]
	// gpu0 {gpu}, key {usb}, web {proxy}, t {tpm}, off {none}           -> [gpu0, key, web]
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./incusos/ ./cluster/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, `incusos.Reboot` undefined.

- [ ] **Step 3: Implement the incusos part**

`member.go` has `memberState(ctx, a, c, member, action string) error`: it connects with `a.Target.Cluster(ctx, c)`, calls `UpdateClusterMemberState(member, api.ClusterMemberStatePost{Action: action})` and waits for the operation within `rebootDeadline`. An error status, or an operation that ended in failure, is `plan.Final`, as `cluster`'s `answered` marks it. `export_test.go` exports what the tests shorten, `rebootDeadline` for one. The `Reboot` spec's `Description` says what section 6.2 says of the reboot, and its `TakesPart` is the `Rebooter` assertion.

- [ ] **Step 4: Run incusos's tests, then commit**

`TestRebootPlan`'s cluster entries fail until step 5. Commit incusos with that test expecting incusos's own entries, and add cluster's to it in step 5's commit.

```bash
git add incusos && git commit -m "incusos: Add reboot"
```

- [ ] **Step 5: Implement `FixedBy`, run cluster's tests, commit**

`readLists` sets it from each instance's expanded devices. Add it to what cluster's part round-trip test covers, and give the fake's instance list in `module_test.go` one instance with a host-path disk, read back with `FixedBy` naming it. The recorded models lack the field, which loads as nil.

```bash
git add cluster && git commit -m "cluster: Read the devices that keep an instance on its member"
```

- [ ] **Step 6: Implement the cluster module's part in the reboot, run both packages, commit**

```bash
git add cluster incusos/reboot_test.go && git commit -m "cluster: Note what an evacuation does and check that what ran runs again"
```

- [ ] **Step 7: Read the command's help**

Run: `go run ./cmd/virga incusos reboot --help | head -30`
Expected: the description, `Arguments:` with `<member>`, `Modules that take part: cluster` and the exit codes.

### Task 8: `virga incusos update`

**Files:**
- Create: `incusos/update.go`
- Modify: `incusos/module.go` (`Operations`), `incusos/export_test.go`
- Test: `incusos/update_test.go`

**Interfaces:**
- Consumes: `plan.Order`, `plan.Before`, `State.Offers`, `Staged`, `rebootEntries`, `RebootArgs`.
- Produces:

```go
type UpdateArgs struct {
	StageOnly bool `flag:"stage-only" help:"Stage the update on every member and reboot none"`
}

// Updater is a module that takes part in an update.
type Updater interface {
	BeforeCheck(p *plan.Plan, c *model.Cluster, a UpdateArgs, member string) // before member's update check
	BeforeFirstReboot(p *plan.Plan, c *model.Cluster, a UpdateArgs)          // once, after the stage
}

// Orderer is a module that constrains the order an update reboots the members in.
type Orderer interface {
	MemberOrder(c *model.Cluster) []plan.Before
}

var Update *op.Operation[UpdateArgs] // Name "update", Summary "Bring every member to the release its provider offers"

// target is the release the update brings every member to, or err. unknown says err is that the provider doesn't tell, which --stage-only passes.
func target(c *model.Cluster) (release string, unknown bool, err error)

// rollOrder is the members in the order they reboot, and why the hooks' constraints can't hold together.
func rollOrder(p *plan.Plan, c *model.Cluster) ([]string, error)

var stageDeadline = 30 * time.Minute // a member's check, its downloads included
```

`target`, decision 1, on the members read:

1. Members that differ in provider name, `server_url` or channel: an error that names two of them.
2. Every member's `Staged` is one release `S` and some member doesn't run `S`: `S`.
3. An `Offer` for the members' `server_url` and channel that was read and names a release: that release.
4. Such an `Offer` with no release: the error `no release carries the members' channel <channel> at <url>, so the provider offers no update`.
5. Otherwise unknown, with why: `what <url> offers isn't read on a real cluster`, `provider <name> doesn't say what it offers` or `the index at <url> couldn't be read: <why>`, each ending `. virga incusos update --stage-only stages what it offers, and a second run rolls it`.

On a part that is `Virtual`, the errors of rules 4 and 5 end with `. A virtual cluster is pinned until a test offers it a release, c.Offer in a scenario`. An environment's mirror is down between runs, so a pinned one meets rule 5, not rule 4.

The plan, for the target `T` of the plan's model:

| Kind | Name | Holds or is done when |
|---|---|---|
| gate | `every member is online, answers on its IncusOS API and is ready` | Each member was read and is ready. Its status is `Online`, or `Blocked` under decision 4, or `Evacuated`, which the third gate judges. |
| gate | `the members agree on provider and channel` | rule 1 finds none that differ |
| gate | `no member is evacuated` | no member is `Evacuated`, but one whose `evacuate <m>` an earlier run began. The refusal names `virga incusos reboot <m>`, which finishes that reboot. |
| gate | `the provider offers a release` | The plan's model gave a target. Else it is `target` on the live model: its error, or, when unknown, nil with `--stage-only` and the reason without. |
| gate | `the order among members holds` | `rollOrder`'s error on the plan's model |
| gate | `no node runs incus-linstor` | as the reboot's, Task 7, with or without `--stage-only` |
| | per member with `Staged != T`, by name: the `BeforeCheck` hooks, then | |
| step | `check <m>` | `Staged` is `T`, or the node's `LastCheck` is after the plan's model's and its status doesn't start with `Failed to` |
| wait | `<m> staged <T>`, `stageDeadline` | `Staged` is `T`. `model.WontRecover` when a check after the plan's failed, `<m>'s check failed: <status>`, or finished without it, `<m> finished its check and staged <what>, not <T>`. Otherwise it reports `<m> has staged <what>, its check says: <status>`, or why the node wasn't read. |
| wait | `every member is online`, `rebootDeadline`, when any member was staged | every member is `Online` |
| | with `--stage-only` the plan ends here, with the posts `every member staged <T>` and `every member is online` | |
| | when any member doesn't run `T`: the `BeforeFirstReboot` hooks, once | |
| | per member that doesn't run `T`, in `rollOrder`: `rebootEntries` | |
| post | `every member runs <T>` | each member's release is `T` |
| post | `every member is online` | |

With the target unknown and `--stage-only`, every member is checked, the wait is `<m> finished its check`, a check after the plan's with one of the two last statuses, and the posts are `the members staged one release` and `every member is online`. A plan whose gates already refuse adds nothing after them.

`check <m>`'s `Say`: `check <m> for updates with POST /1.0/system/update/:check on its IncusOS API, which updates its applications at once and stages the OS`. A plan that stages notes: `Incus restarts on each member as its check updates it, and the members behind are Blocked until the last one is staged`.

`rollOrder`'s preference, decision 11: members whose roles have neither `database` nor `database-leader`, then those with `database`, then the one with `database-leader`, each group by name. The constraints are every `Orderer`'s, in module order.

- [ ] **Step 1: Write the failing tests**

All on `recorded(t, "clustered.json")`, changed in the test: each node's `Release`, `NextRelease`, `Provider` and `Update`, and `Offers`. A helper `offered(c, release)` gives every node the provider `images` at one URL on `stable` and the model that one offer.

```go
func TestTarget(t *testing.T) {
	// all run A, nothing staged, offer B                       -> B
	// all staged B, node-1 already runs B, offer C             -> B
	// all run B, nothing staged, offer B                       -> B
	// channel virga-pinned, its offer with no release          -> error containing "no release carries" and "virga-pinned"
	// provider operations-center                               -> unknown, "provider operations-center doesn't say what it offers"
	// a part that isn't Virtual, provider images, no Offers    -> unknown, "isn't read on a real cluster"
	// the offer Unread "connection refused"                    -> unknown, the reason in the text
	// the virga-pinned, operations-center and Unread rows, on a Virtual part -> the text ends with "offers it a release, c.Offer in a scenario"
	// node-2 on channel daily                                  -> error naming node-1 and node-2
}

func TestUpdatePlan(t *testing.T) {
	// all run A, offer B, node-1 the database leader, modules incusos and cluster.
	// entries: [check node-1, node-1 staged B, check node-2, node-2 staged B, check node-3, node-3 staged B,
	//           every member is online,
	//           every member but node-2 is online, evacuate node-2, reboot node-2, node-2 is ready and back in the cluster, restore node-2,
	//           the same five for node-3, then for node-1]
	// posts have "every member runs B", "every member is online" and "what ran on node-<n> runs again" for each
	// every gate holds on c, and p.Validate() is nil
}

func TestUpdateStageOnly(t *testing.T) {
	// StageOnly: the entries end at "every member is online", no step is named evacuate, reboot or restore,
	// and the posts are "every member staged B" and "every member is online"
}

func TestUpdateRollsOnlyWhatIsBehind(t *testing.T) {
	// node-1 runs B, node-2 runs A with B staged, node-3 runs A with nothing staged, offer B:
	// the only check is node-3's, and the reboots are node-2's and node-3's
	// all run B: no entry at all, and every post holds on c
}

func TestRollOrder(t *testing.T) {
	// roles node-1 [database-leader], node-2 [database], node-3 [] -> [node-3, node-2, node-1]
	// all [database] but node-2 the leader                         -> [node-1, node-3, node-2]
}

func TestUpdateGates(t *testing.T) {
	// node-2 Offline: the first gate fails and names node-2
	// node-2 Blocked, nothing staged: it fails. After p.SetBegan([]string{"check node-1"}) it holds.
	// node-2 Blocked and node-1 with B staged over A: it holds
	// node-2 Evacuated: "no member is evacuated" fails and its text has "virga incusos reboot node-2".
	//   After p.SetBegan([]string{"evacuate node-2"}) it holds.
	// the unknown target without --stage-only: "the provider offers a release" fails with the reason. With it: holds.
	// node-1 with the application incus-linstor: "no node runs incus-linstor" fails, with --stage-only too
}

func TestCheckStepDone(t *testing.T) {
	// planned LastCheck t0. live: staged B -> done. LastCheck t0 -> not done.
	// LastCheck after t0, status "Checking for OS updates" -> done.
	// LastCheck after t0, status "Failed to check for OS updates" -> not done
}

func TestStageWaitGivesUpWhenTheCheckStagedNothing(t *testing.T) {
	// live: LastCheck after t0, status "OS update check completed", nothing staged:
	//   errors.Is(err, model.ErrWontRecover), and the text has "node-1 finished its check and staged A, not B"
	// live: LastCheck after t0, status "Failed to check for OS updates": ErrWontRecover, the status in the text
	// live: LastCheck after t0, status "Checking for application updates": an error that isn't ErrWontRecover
	// live: status "IncusOS has been updated to version B", NextRelease B: nil
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./incusos/ -run 'TestTarget|TestUpdate|TestRollOrder|TestCheckStep|TestStageWait' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, `incusos.Update` undefined.

- [ ] **Step 3: Implement `update.go`**

`planUpdate` computes `target` and `rollOrder` once on the plan's model, adds the six gates, and stops there when the target has an error or is unknown without `--stage-only`. When `rollOrder` fails it rolls in the preferred order, which the gate refuses anyway. `Update`'s `TakesPart` holds for a module that is an `Updater`, an `Orderer` or a `Rebooter`. Its `Description` says what section 6.2 says, and its `Examples` are `virga incusos update`, `virga incusos update --stage-only`, `virga incusos update --dry-run` and `virga incusos update --detach`. `export_test.go` exports `target` as `Target`.

- [ ] **Step 4: Run the tests, read the help, commit**

Run: `go test ./incusos/ 2>&1 | grep -E '^(FAIL|ok|---)' && go run ./cmd/virga incusos update --help | grep -E 'stage-only|take part'`
Expected: `ok`, the flag's line and `Modules that take part: cluster`.

```bash
git add incusos && git commit -m "incusos: Add update"
```

### Task 9: The test module takes part in the update and the reboot

**Files:**
- Modify: `test/hooked/hooked.go`
- Test: `incusos/hooks_test.go` (new, `package incusos_test`)

**Interfaces:**
- Consumes: `incusos.Updater`, `incusos.Orderer`, `incusos.Rebooter`.
- Produces: in `hooked.Module`, the field `Order func(c *model.Cluster) []plan.Before`, nil for no constraint, and the moments `before check <m>`, `before first reboot`, `before reboot <m>` and `after reboot <m>`, each a gate, a step and a postcondition named `<label> <moment>`, as its other moments are.

- [ ] **Step 1: Write the failing tests**

```go
func TestUpdateHooks(t *testing.T) {
	// modules incusos, cluster, hooked a. All run A, offer B, node-1 the leader.
	// The steps, in order, have: a before check node-1 right before check node-1, and the same for node-2 and node-3,
	// a before first reboot after "every member is online" and before every evacuate,
	// a before reboot node-2 before "every member but node-2 is online", a after reboot node-2 between
	// "node-2 is ready and back in the cluster" and restore node-2, and the same for node-3 and node-1.
	// With --stage-only: the three before check moments and no other.
}

func TestRebootHooks(t *testing.T) {
	// Reboot of node-2: a before reboot node-2 first, a after reboot node-2 right before restore node-2
}

func TestOrderConstraintIsHonoured(t *testing.T) {
	// hooked a with Order: the leader before every other member. The reboot steps are node-1's first.
}

func TestContradictingOrdersFailAGate(t *testing.T) {
	// hooked a says node-1 before node-2 (a), hooked b says node-2 before node-1 (b).
	// "the order among members holds" fails with "node-1 before node-2 (a), node-2 before node-1 (b)", and p.Validate() is nil.
}

func TestTakesPart(t *testing.T) {
	// Update.TakesPart and Reboot.TakesPart hold for hooked.Module{} and cluster.Module{}, not for incusos.Module{}
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./incusos/ -run 'Hooks|Order|TakesPart' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL, `hooked.Module` has no field `Order`.

- [ ] **Step 3: Implement the methods on `hooked.Module`, with its three `var _` lines**

- [ ] **Step 4: Run every package that loads the module, then commit**

Run: `go test ./incusos/ ./cluster/ ./runtime/ 2>&1 | grep -E '^(FAIL|ok|---)'`

```bash
git add test/hooked && git commit -m "tests: Give the hooked module the update's and the reboot's moments"
git add incusos && git commit -m "incusos: Test the update's and the reboot's hooks"
```

### Task 10: `--detach` and `virga operation wait`

**Files:**
- Modify: `runtime/operate.go` (`Request`, `Operate`, `goOn`), `runtime/record.go`, `runtime/export_test.go`, `cli/cli.go` (`exitCode`, the root's help), `cli/operation.go` (`addRunFlags`, `operationCommand`, `operate`), `cli/records.go`
- Create: `cli/detach.go`
- Test: `runtime/operate_test.go`, `runtime/record_test.go`, `cli/cli_test.go` (`TestMain`), `cli/operation_test.go`, `cli/records_test.go`

**Interfaces:**
- Produces:

```go
// package runtime
// in Request
Detach func(id string) // set: Operate stops once the record is written, leaves it held by no process and calls Detach with its id

func GoOn(id string) string // was goOn

// ErrRunning means the operation hadn't ended when the wait's timeout passed.
var ErrRunning = errors.New("the operation is still running")

// Wait is the record of operation id once it has ended: done, abandoned, or unfinished with no process that may run it.
func (s *Records) Wait(ctx context.Context, id string, timeout time.Duration) (Record, error)

// package cli
const DetachedEnv = "VIRGA_DETACHED" // set for the process --detach starts
func Detached() bool                 // whether this process was started by --detach

// handOver starts this binary as virga operation resume <id> --yes and returns once the record has its run.
func (a *app) handOver(cmd *cobra.Command, id string) error
```

- [ ] **Step 1: Write the failing runtime tests**

```go
func TestOperateDetaches(t *testing.T) {
	// A plan with a gate and one step. Request{Detach: func(id string) { got = id }}:
	// Operate is nil, got is the record's id, the record is Unfinished with one run and a zero Holder,
	// the step's Do didn't run and the record's log has no step line.
	// Then Request{Resume: got}: nil, the step ran once, and the record is Done with two runs.
}

func TestDetachNeedsARecord(t *testing.T) {
	// Request{Detach: f, By: a carrier}: errors.Is(err, ErrRefused), the text has "keeps no record", and f wasn't called
	// Request{Detach: f} whose gate fails: ErrRefused, no record, f wasn't called
	// On home(t)'s real cluster with a Confirm that answers no: ErrRefused, no record, f wasn't called
}

func TestWaitReturnsWhenTheRecordEnds(t *testing.T) {
	// An operation whose step blocks on a channel runs in a goroutine. Wait(ctx, id, time.Minute) is called,
	// the channel is closed, and Wait returns the record with Status Done and a nil error.
}

func TestWaitTimesOut(t *testing.T) {
	// The same operation, still blocked: Wait(ctx, id, 50*time.Millisecond) returns the record,
	// held by this process, and errors.Is(err, ErrRunning)
}

func TestWaitOnAFailedOperation(t *testing.T) {
	// unfinished(t, ...)'s record: Wait returns at once, well within a 1 minute timeout,
	// with Status Unfinished, its Failure set and a nil error
}

func TestWaitOnAnOperationWhoseProcessIsGone(t *testing.T) {
	// A record.json rewritten with the Holder of a process that has ended, a `true` started and waited for:
	// Wait returns at once with Status Unfinished and a nil error
}

func TestWaitNoRecord(t *testing.T) {
	// errors.Is(err, ErrNoRecord)
}
```

- [ ] **Step 2: Run them, see them fail, implement, run, commit**

In `Operate`, a request with `Detach` and a carrier is refused before anything is observed. After `begin`, a request with `Detach` saves the record with a zero `Holder`, calls `Detach` and returns nil, with no gate line logged and no entry carried out. A record between that save and the child's resume is unfinished and unheld, which is what a resume takes.

`Wait` reads the record at once and then every second, a `var waitInterval` that tests shorten. It has ended when its status isn't `Unfinished`, or when `holding` says no process elsewhere and none here. A cancelled context returns its error.

Run: `go test ./runtime/ 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: `ok`

```bash
git add runtime && git commit -m "runtime: Hand a confirmed record over and wait for one to end"
```

- [ ] **Step 3: Write the failing cli tests**

`TestMain` gets a first branch, before it points the environment at its own directories: when `cli.Detached()`, it exits with `cli.Run` of `os.Args[1:]` on the configuration the detach tests use, so the child sees the parent's `INCUS_CONF` and state. The tests' fake nodes live in the parent, which outlives the child's run. One of the test module's operations has a gate that fails only in a detached process, by `cli.Detached()`.

```go
func TestDetachAsksThenHandsOver(t *testing.T) {
	// On a fake remote home with a Confirm that counts and answers yes: "<module> <operation> --cluster home --detach"
	// exits 0, stdout lists the plan and ends with "operation <id>: detached, virga operation wait <id> waits for it",
	// and Confirm was called once.
	// Then "operation wait <id> --timeout 1m" exits 0 with "operation <id>: done", and the record has two runs.
	// <state>/virga/runs/<the parent's run>/detached.stdout has the child's "operation <id>: done".
}

func TestDetachRefusedInTheForeground(t *testing.T) {
	// A gate that fails: exit 2, stderr has the gate's reason, stdout has no "detached", and no record exists.
	// A Confirm that answers no: exit 2 and no record.
	// "--detach --dry-run": exit 2, stderr has "--detach runs in the background and --dry-run changes nothing".
	// An operation with a Command, "--detach": exit 2, stderr has "keeps no record".
}

func TestDetachWhoseChildIsRefused(t *testing.T) {
	// The operation whose gate fails in a detached process: exit 1, stdout has no "detached",
	// stderr has the gate's reason as the child printed it, "ended before it took operation <id>"
	// and "virga operation resume <id>". The record is Unfinished and held by no process.
}

func TestOperationWait(t *testing.T) {
	// On records made as records_test.go makes its own:
	// a done record:        exit 0, stdout "operation <id>: done"
	// an unfinished one:    exit 1, stderr has "operation <id> is unfinished", its failure and "virga operation resume <id>"
	// an abandoned one:     exit 1, stderr has "operation <id> was abandoned"
	// no such id:           exit 2
	// one held by this test's process, --timeout 100ms: exit 3, stderr has "operation <id> is still running after 100ms"
	// --timeout 0 and --timeout nonsense: exit 2
	// operation wait --help names the four exit codes
}
```

- [ ] **Step 4: Run them and see them fail**

Run: `go test ./cli/ -run 'Detach|OperationWait' 2>&1 | grep -E '^(FAIL|ok|---)'`
Expected: FAIL.

- [ ] **Step 5: Implement the cli part**

- `addRunFlags` gains `--detach`, `run in the background and print the operation's id, which virga operation wait waits for`. `operationCommand` and `resume` pass it on, and both refuse it with `--dry-run` as a usage error before a run starts.
- `a.operate` with `--detach` sets `Request.Detach` to keep the id, runs `Operate` as now, the environment's lock held around it, and calls `handOver` once the lock is released and an id was kept.
- `handOver`, decision 8: the files `detached.stdout` and `detached.stderr` in the run's directory at mode 0600, then `exec.Command` of `os.Executable()` with `operation resume <id> --yes`, and `--format json` when the command has it, `os.Environ()` plus `VIRGA_DETACHED=1`, no stdin, the two files and `SysProcAttr{Setsid: true}`. Then every 200 milliseconds: when the record has more runs than it had at the start, say the `detached` line of decision 8 with kind `operation` and return nil. When the process has ended first, copy `detached.stdout` to stdout and `detached.stderr` to stderr and return the error `the detached process ended before it took operation <id>, which is unfinished. <runtime.GoOn(id)>`. A cancelled context sends the child SIGTERM, waits for it and ends the same way.
- `virga operation wait <id>` with `--timeout`, a duration, `5m` unless given, in `records.go`, added to the group and to its help's first line. It prints `operation <id>: done` on stdout for a done record. An unfinished one is the error `operation <id> is unfinished: <failure, or "its process is gone">. <runtime.GoOn(id)>`, an abandoned one `operation <id> was abandoned`, and `ErrRunning` becomes `operation <id> is still running after <timeout>, at <kind> <name>` with the last line of the record's log, or without the clause when the log is empty.
- `exitCode` returns 3 for `runtime.ErrRunning`. The root's help and the `operation` group's help name it as `virga operation wait`'s own.

- [ ] **Step 6: Run the package's tests, read the help, commit**

Run: `go test ./cli/ 2>&1 | grep -E '^(FAIL|ok|---)' && go run ./cmd/virga cluster bootstrap --help | grep detach`
Expected: `ok` and the flag's line.

```bash
git add cli && git commit -m "cli: Add --detach and virga operation wait"
```

### Task 11: `TestUpdate`

**Files:**
- Create: `test/system/update_test.go`
- Modify: `test/system/main_test.go` (`TestMain`), `test/system/layers_test.go` (the probe's start as a shared helper)
- Create, by the test: `test/models/three-staged.json`
- Test: `incusos/recorded_test.go`

**Interfaces:**
- Consumes: `harness.Start`, `c.Offer`, `c.Refused`, `c.Do`, `incusos.Update`, `incusos.Reboot`, `hooked.Module.Order`, `cli.Detached`, `virga.Run`, `stableReleases`, `databaseLeader`, `runVirga`, `recordModel`, `runSteps`.
- Produces: `func updateSetup(top *topology.Topology, log *hooked.Log) virga.Setup`, the modules `incusos`, `cluster` and `hooked.Module{Label: "a", Log: log, Order: leaderFirst}`, the layer `cluster.Clustered` and the topology. `func leaderFirst(c *model.Cluster) []plan.Before`, the member with the role `database-leader` before each other, `Why: "the test reboots the leader first"`. `func startProbe(t *testing.T, name, node string) *probe.Probe`.

`TestMain`, after it sets `XDG_STATE_HOME`: when `cli.Detached()`, it calls `virga.Run(updateSetup(topology.Reference(), &hooked.Log{}))`, which exits. The test's own `--detach` then starts the test binary as `operation resume <id> --yes`, the update's process, with the modules the test itself runs.

The test skips with a line when `stableReleases` gives one release only. Its steps, each a subtest through `runSteps`:

| Step | What it does | What it requires |
|---|---|---|
| `staged` | One subtest. It sets `VIRGA_ENV` and `VIRGA_RELEASE` with `t.Setenv`, to the test's environment and the older release, and calls `harness.Start(t, setup, cluster.Clustered, nil)` with its own `t`, so the lock and the mirror last until it ends and are gone before `probe`. The three below are its subtests. | every member runs the older release |
| `staged/pinned` | `c.Refused(t, incusos.Update.With(incusos.UpdateArgs{}))` | the refusal has `offers it a release` |
| `staged/stage` | `c.Offer(t, newer)`, then `c.Do(t, incusos.Update.With(incusos.UpdateArgs{StageOnly: true}))`. A goroutine observes every 5 seconds meanwhile, with a run of its own, and keeps each change of a member's status, its node's `Route`, whether it was read and its `Fallback.Active`. | The log has `a do before check node-<n>` for each node, in node order. Every member has staged the newer release and still runs the older, and is `Online`. The watcher's lines are logged under `settles:` with each release's Incus version. |
| `staged/record` | `recordModel(t, config, "three-staged.json")` | |
| `probe` | `startProbe(t, name, "node-2")` | its marker reads back |
| `refused` | `virga incusos reboot node-9 --detach --env <name>` | exit 2 from the foreground, stderr has `node-9 isn't a member of the cluster`, stdout has no `detached`, and `virga operation list` has no new record |
| `dryrun` | `virga incusos update --dry-run --env <name>` | exit 0. No `check` step is listed, and the first `reboot` step listed is the database leader's. A note says evacuating node-2 stops `default/virga-probe-node-2 (device data)`, which a device keeps on node-2. |
| `detach` | `virga incusos update --detach --env <name>` | exit 0 within a minute, and stdout has `operation <id>: detached` |
| `pieces` | `virga operation wait <id> --timeout 20s`, then `--timeout 5m` until it exits 0, eight times at most | the first exits 3 with `still running` on stderr, the last exits 0 with `operation <id>: done`, and none exits 1 or 2 |
| `hooks` | `virga operation log <id>` | It has the steps `a before first reboot`, and `a before reboot <m>` and `a after reboot <m>` for each member, done, each in the place Task 9's `TestUpdateHooks` gives it. The first `reboot` step is the leader's that `dryrun` listed. |
| `updated` | `virga status --format json` | every member runs the newer release and is `Online`, `cluster.Healthy` holds, the probe's marker is intact |
| `reboot` | `virga incusos reboot node-2 --env <name>` | exit 0. Its log has `evacuate node-2`, `reboot node-2` and `restore node-2` done. The probe's container runs again, still on node-2, as the plan's note said, and its marker is intact. |
| `delete` | `virga env delete <name>` | exit 0 |

- [ ] **Step 1: Write the test and `TestMain`'s branch**

- [ ] **Step 2: Run it in the background, its output in a file**

Run: `just system -run TestUpdate > "$TMPDIR/update.log" 2>&1` in the background, then `grep -E '^(=== RUN|--- |FAIL|ok|PASS)' "$TMPDIR/update.log"`.
Expected: every step `--- PASS`, in 20 to 30 minutes.

- [ ] **Step 3: Read what the stage settled**

Run: `grep -A30 'settles:' "$TMPDIR/update.log" | cut -c1-200`

Three answers for Task 12, each from the lines: whether the two releases ship different Incus versions, so that a member was ever `Blocked`. By which route a member staged ahead of the others was read, `member` or `fallback`. Whether its fallback listener went active while its Incus waited.

**If the stage wait of the first member times out because no route reads it, stop.** That is the case section 14 says staging then reads on the fallback listener, and the client already tries it. Report the watcher's lines and the run's log, and change nothing more until the user has decided.

- [ ] **Step 4: Add the decide test on the recorded model**

```go
// incusos/recorded_test.go
func TestUpdateRollsWhatIsStaged(t *testing.T) {
	c := recorded(t, "three-staged.json")
	// incusos.Target(c) is the release every node has as NextRelease, not unknown, no error,
	// though the model's Offers can't be read any more.
	// Update's plan on c has no step named check, and one reboot step per member.
}
```

- [ ] **Step 5: Run the whole suite once**

Run: `just system > "$TMPDIR/system.log" 2>&1` in the background, then `grep -E '^(--- FAIL|FAIL|ok)' "$TMPDIR/system.log"`.
Expected: `ok`, no `FAIL`, within the recipe's 120 minutes. Note how long `TestUpdate` and the whole run took, for Task 12.

- [ ] **Step 6: Commit**

```bash
git add test/system && git commit -m "tests: Add TestUpdate"
git add test/models/three-staged.json incusos/recorded_test.go && git commit -m "incusos: Test the update's roll on a recorded model"
```

### Task 12: SPEC.md

**Files:**
- Modify: `docs/SPEC.md`

Print only the section being edited, `sed -n '/^#### <heading>/,/^####/p'`. The file is about 165 KB.

- [ ] **Step 1: Record the decisions, each in the section that owns it**

| Decision | Section |
|---|---|
| 1, 3, 4 | 6.2 "Its part of the model", a row for the offers, and "`virga incusos update`": the target's order, the check step's `Done`, the wait's two ways to give up, the `Blocked` exception |
| 2 | 6.2 "Its part of the model", the boot's time, and "`virga incusos reboot <member>`", step 4 and 5 |
| 5, 6 | 6.2 "Reaching a node's IncusOS API": the second route's row and the bullet on a real node's listener |
| 7 | 6.2 "`virga incusos reboot <member>`", step 3: what Incus's `auto` moves, copies and stops, with where it was read, and the plan's notes. 6.3: the cluster module's part in the reboot, and `FixedBy` in the row of its part's instances, with the per-device rule. |
| 13 | 6.2, a gate row in both operations' tables |
| 8 | 5.6 "Detached operations", and 9's flag table |
| 9 | 5.6 "Detached operations", 9 "The commands" and "Where Virga differs from the Incus CLI", the exit codes |
| 10 | 5.3 "Updating in a test", and 10.1's table of calls, a row for `c.Offer(t, release)` |
| 11 | 5.6 "Order among members" and 6.2's last paragraph |
| 12 | 10.1 "The probe" |

Drop "comes with phase 6" and "from phase 6" wherever the text still says it: 5.6, 6.1, 9.

- [ ] **Step 2: Write what the phase settled**

In 6.2 "Reaching a node's IncusOS API" and in 15.2's second row, say what Task 11 step 3 saw, with the two releases and their Incus versions, in place of "read from the code and not yet seen working". When the releases shipped one Incus version and no member was ever `Blocked`, say that the question stays open and why, and leave it in section 14 under the phase whose update first crosses an Incus version.

- [ ] **Step 3: Sections 10.2, 11 and 14**

- 10.2: a paragraph for phase 6 after phase 5's, in the same voice: what `TestUpdate` does, that its update's process is the test binary started again, how long it and `just system` take.
- 11: "Phases 1 to 6 are built", and the row `update, reboot` with the date of the passing run and its two releases.
- 14, phase 6: its proof as run. Phase 8's **Delivers** gains the environment's release following an update, and phase 7's the offer read once per run by the update alone, each with the why from "Left for later" above and the test that would prove it. Phase 10's **Delivers** paragraph gains, after its poweroff sentence: until then `virga incusos update` and `reboot` refuse a cluster whose nodes run `incus-linstor` and name the linstor module, since nothing waits for `Synced` between members.

- [ ] **Step 4: Check and commit**

Run: `just check 2>&1 | tail -3 && grep -c 'from phase 6\|with phase 6\|in phase 6' docs/SPEC.md`
Expected: no `failed:` line. The count is of lines in section 14 only.

```bash
git add docs/SPEC.md && git commit -m "docs: Describe the update, the reboot and detached operations as built"
```

- [ ] **Step 5: The last look**

Run: `just check 2>&1 | tail -3 && just test 2>&1 | grep -E '^(FAIL|ok)' | grep -c FAIL && git log --oneline main..HEAD | wc -l`
Expected: no `failed:` line, `0`, and the branch's commits.
