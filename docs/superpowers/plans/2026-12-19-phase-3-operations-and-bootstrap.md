# Phase 3: Operations and Bootstrap Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga cluster bootstrap` and `virga cluster join` turn installed nodes into the reference cluster, as operations that observe, plan, refuse on a failed gate, print a dry run, record what they did and resume from that record.

**Architecture:** `plan` holds the four kinds of entry and the notes, and `op` turns a spec and its arguments struct into an operation the CLI, a test and a record can all name. `runtime` carries a plan out: gates on the live model, the listing and the confirmation, steps with their `Done` asked before and after, waits with a remedy, postconditions, and the record that resuming works from. `incusos` gains the storage part, the drive rule with its gates, steps and what it keeps. `cluster` gains bootstrap and join with their hooks. `cli` derives `virga <module> <operation>` and `virga <module> <check>` from the loaded modules and adds `virga operation`.

**Tech Stack:** Go 1.26.10, `github.com/lxc/incus/v7` (`client`, `shared/api`, `shared/cliconfig`, `shared/tls`), `github.com/lxc/incus-os/incus-osd/api`, `github.com/spf13/cobra` with `pflag`, `golang.org/x/term` (already in `go.sum`, becomes a direct dependency).

**Spec:** `docs/SPEC.md` section 14 "Phase 3: operations and bootstrap", which draws on sections 5.5 "What a module keeps", 5.6, 6.1, 6.2 "Reaching a node's IncusOS API", 6.3 "`virga cluster bootstrap`", "`virga cluster join <node>`" and "The drive rule", 7.2, 7.4, 8.1, 8.2, 9 and 10.2. Read those before a task. Where this plan and the spec differ, the spec is right, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`, Go 1.26.10. Package names are the ones in SPEC 5.1. This phase adds `plan` and `op`.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. `just check` runs the license check.
- **Name the remote in every incus command,** `virga:` for test machines. This workstation's default remote is a production cluster.
- **Nothing of this phase is run against a real cluster.** No command with `--cluster`, by an executor or by anyone on the executor's behalf, and never `go run` or a fresh build with `--cluster`. The paths behind `--cluster` are proven on the fakes of `internal/fake`.
- The engine imports no module. `incusos` and `cluster` are imported by `cmd/virga`, by each other's public parts and by `test/` only. A module never imports cobra. `test/lint/engine-imports-no-module.sh` enforces both.
- Operations and observers never use the incus-agent, SPEC 7.2. Only the substrate, the install and the diagnosis of a failure do.
- The model, a record and the run's log hold no secrets. A join token lives no longer than the step that asked for it and is never printed, logged or recorded. A request's body is never logged.
- A wipe is never implied. A plan holds a wipe step only for a drive `--wipe` names.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values from the spec: a wait polls every 10 seconds, operation records are in `<state>/virga/operations/<id>/`, what modules keep about a real cluster is in `<state>/virga/clusters/<fingerprint>/` and about an environment in `user.virga.kept.<module>`, Incus serves the IncusOS API under `/os` on port 8443, a virtual node's fallback listener is on `:8445`, a virtual drive's id is `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_<drive>`.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `go.mod: Add X` for `go.mod` and `go.sum` alone, `tests:` for `test/`, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit a package before the tests of another package that use it.
- Unit tests only where logic is pure or a fake HTTP server is enough. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`.

## Decisions this plan makes

The spec leaves these open. Task 12 records each in SPEC.md.

1. **A step's `Done` is a `model.Check`,** asked of a fresh observation. Whether a step is done is then decided from the model like everything else, and a decide test can ask it of a recorded model.
2. **A step fails at once on an error the cluster answered, and `Done` decides only when the answer was lost.** An answered error is an error status or an operation that ended in failure, and a `Do` marks it with `plan.Final`. The mark means that waiting for `Done` can't change the outcome, so it is also for a failure that isn't the cluster's, such as a keeper that couldn't save. Any other error, a connection that broke or a timeout, leaves the decision to `Done` until the step's deadline: a join whose request loses its connection while Incus restarts is done when the member shows up. SPEC 5.6 says a step that never becomes done has failed "whatever `Do` returned", and this adds that an answered error doesn't wait for that. An error nobody marked counts as a lost answer, so a `Do` that forgets the mark costs its deadline and never fails a step that took effect. A step without a `Done` fails when `Do` does.
3. **The join asks for its token and joins in one step.** SPEC 6.3 lists them as steps 4 and 5. A token is a secret, and a record that could resume between the two would have to hold it.
4. **The step that clears a leftover certificate is always in a join's plan.** A resume rebuilds the plan from the recorded model, which was observed before the join failed, so a step planned only when a certificate is seen would never appear. Its `Done` holds when the node is a member or the trust store has no server certificate of its name. At Incus v7.8.0 a join that fails on its pools leaves the node's certificate trusted, and a retry from the same node with the same certificate goes through anyway, Task 11's `settles`. So the step is for a node that comes back with a new certificate under the old name.
5. **A gate passes on what its own operation already did.** A node that is a member of the cluster being formed passes "isn't clustered". Without that a bootstrap could never be resumed or run twice.
6. **Bootstrap and join refuse a cluster without a topology,** which in this phase is every real cluster, SPEC phase 2 decision 6. Bootstrap's step 6, adding the remote, and its `--cluster <name>` for a remote that doesn't exist yet come with real topologies.
7. **The listing of a plan is printed for `--dry-run`, before a real cluster's confirmation and on a resume.** A first run on an environment prints its gates, its notes and one line per entry as it ends, SPEC 7.4.
8. **A confirmation is the word `yes`,** typed after the header that names the cluster.
9. **`--dry-run` is allowed while an operation is unfinished** and says so in a note. It changes nothing, so it starts nothing.
10. **Postconditions share one deadline of 5 minutes,** and run as one wait named `postconditions`, so a timeout prints the diagnosis.
11. **A wait whose remedy changed nothing prints the diagnosis too,** as a timeout does.
12. **`virga operation` is `list`, `show`, `log`, `resume`, `abandon` and `delete` here.** `wait` comes with `--detach` in phase 6. A spec's `Command` comes with the external command contract in phase 5, the order among members with the update in phase 6.
13. **The trust store's certificates join the cluster module's part,** by name, type and fingerprint, for decision 4.
14. **The core's `Server` gains the address that answered and the certificate's fingerprint.** The plan's header needs both, SPEC 7.2, and the fingerprint names a real cluster in records and kept state.
15. **Parallel installs are how `install.Nodes` has worked since phase 1.** This phase proves them with three nodes.
16. **A pool of one drive is `zfs-raid0`.** More drives need a `layout` in the pool's settings, one of IncusOS's pool types. The Incus pool's source is the volume `incus` in the IncusOS pool of the same name, `data/incus`.

## Before the first system test

The same three things as phases 1 and 2, which the user has done on this workstation: the `virga` remote, `VIRGA_POOL` if an existing pool is used, and `VIRGA_SECUREBOOT=true`. Task 11 runs three nodes at once and needs about 12 GiB of free memory. An executor asks when something is missing, it doesn't do it.

A fourth for this phase: `VIRGA_RELEASE=202612151427`, which the user has set in the workstation's mise environment. IncusOS 202612182214, the newest stable, hangs at boot on this workstation, so Task 6's `TestCLI` and Task 11's `TestBootstrap` install 202612151427 until a newer release boots. That release is in the store. The cause is upstream, the ISO boot path of systemd 263, and not the VMs or Virga. It isn't Virga's to address, so it stays out of `docs/SPEC.md`. A system test that is run without the variable installs the newest stable and hangs at a node's first boot: check `mise env` before reading anything else into that.

## Review Focus

1. **A wipe nobody asked for, or of the wrong drive.** `--wipe` naming a node or drive the topology lacks, a drive no pool uses, a boot drive, or a drive in another pool is refused in a gate with exit code 2 and no request sent. A plan without `--wipe` holds no wipe step, whatever the model. A resume that adds `--wipe` for a drive an earlier run already put in its pool wipes nothing and says so. Tests in Tasks 8 and 10.
2. **A resume of the wrong thing:** an id no record has, a record that is done or abandoned, one of another cluster, one whose process is still running, one whose operation or module this binary lacks. Each is refused with exit code 2 and says why, and nothing changes. Tests in Tasks 5 and 7.
3. **A real cluster and a stdin that isn't a terminal.** Without `--yes` the operation is refused with exit code 2 and names `--yes`. It never waits. `--dry-run` asks nothing. Tests in Tasks 4 and 7.
4. **A `Do` and a cluster that disagree.** `Do` returns nil and nothing changed: the step fails at its deadline with the last report. `Do` loses its answer and the change took effect: the step is done. `Do` loses its answer and nothing changed: the step fails at its deadline with `Do`'s error. The cluster answers with an error: the step fails at once, whatever changed. Tests in Task 4.
5. **A record cut short by a kill.** A last log line without its end is ignored, `record.json` is replaced whole or not at all, and a record whose model names a module the binary lacks refuses the resume with the module named. Tests in Task 5.

---

## File structure

| File | Responsibility |
|---|---|
| `plan/plan.go` | `Plan`, `Step`, `Wait`, `Action`, `Hooks`, `Final` |
| `op/op.go` | `Spec`, `Operation`, `Definition`, `Intent`, `Owner`, `Find` |
| `op/args.go` | the arguments struct: its tags, parsing and JSON |
| `model/model.go` | `Server.Address`, `Server.Fingerprint`, `HasPart` |
| `module/module.go` | `Observe`'s kept document, `Keeper` |
| `module/target.go` | `Target.ID`, `Keeper`, `Earlier`, `Identity` |
| `topology/topology.go` | `Section`, `CheckModules` |
| `runtime/wait.go` | waits on a `plan.Wait`, the remedy |
| `runtime/operate.go` | carrying out a plan: gates, listing, confirmation, the walk, postconditions |
| `runtime/record.go` | operation records |
| `runtime/keep.go` | kept state of a real cluster, as files |
| `substrate/host.go`, `substrate/machine.go` | the host's trace: requests, agent commands, console reads |
| `env/keep.go` | kept state on the project |
| `cli/operation.go` | module nouns: operations and checks as commands |
| `cli/records.go` | `virga operation` |
| `incusos/storage.go` | the drive rule, the storage steps, what the module keeps |
| `cluster/settings.go` | the topology's `cluster` section |
| `cluster/bootstrap.go`, `cluster/join.go` | the two operations, their hooks and steps |
| `test/hooked/hooked.go` | a test-only module that takes part in every hook |
| `test/system/bootstrap_test.go` | the phase's proof |

---

### Task 1: plans

**Files:**
- Create: `plan/plan.go`
- Test: `plan/plan_test.go`

**Interfaces:**

```go
// Package plan is what an operation decides to do: gates, steps, waits, postconditions and notes.
package plan

// DefaultStepDeadline is how long a step's Done may take to hold after Do when the step names none.
const DefaultStepDeadline = time.Minute

type Plan struct{ /* unexported */ }

func New(modules []module.Module) *Plan // modules in module order, for Hooks

func (p *Plan) Gate(name string, check model.Check)
func (p *Plan) Step(s Step)
func (p *Plan) Wait(w Wait)
func (p *Plan) Post(name string, check model.Check)
func (p *Plan) Note(text string)

func (p *Plan) Gates() []model.NamedCheck
func (p *Plan) Entries() []Entry // steps and waits, in the order they were added
func (p *Plan) Posts() []model.NamedCheck
func (p *Plan) Notes() []string
func (p *Plan) Validate() error

// Hooks are the plan's modules that implement H, in module order.
func Hooks[H any](p *Plan) []H

// Entry is a step or a wait. Exactly one is set.
type Entry struct {
	Step *Step
	Wait *Wait
}

func (e Entry) Kind() string // "step" or "wait"
func (e Entry) Name() string

type Step struct {
	Name     string        // unique among the plan's steps: "join node-2"
	Say      string        // what it does, as a runbook's line
	Do       func(ctx context.Context, a *Action) error
	Done     model.Check   // nil: the operation's record decides whether it ran
	Deadline time.Duration // for Done after Do, DefaultStepDeadline when 0
}

// Final marks err as a failure that waiting for Done can't change, so its step fails at once.
func Final(err error) error

// IsFinal reports whether err, or an error it wraps, was marked by Final.
func IsFinal(err error) bool

type Wait struct {
	Name     string
	Check    model.Check
	Deadline time.Duration
	Remedy   *Step         // run once when the report hasn't changed for Stall. nil: none.
	Stall    time.Duration
}

// Action is what a step's Do works with.
type Action struct {
	Target *module.Target
	Say    func(text string)                    // a line of the run
	Keep   func(module string, doc any) error   // replaces what the module keeps, SPEC 5.5
}
```

Decisions:
- `plan` imports `model` and `module`. `module` never imports `plan`, which is why hook interfaces live in their owner's package and `Hooks` is here.
- A name is unique within its kind: among gates, among steps, among waits, among postconditions. `Validate` names the kind and the name of the first clash.
- `Validate` also refuses an empty name, a step without `Do`, a wait without `Check` or with a `Deadline` of 0, and a `Remedy` without `Do` or with a `Stall` of 0.
- The entries add nothing and check nothing when they're added, so a hook can't fail a plan halfway. `Validate` is the runtime's to call.
- `Final` is for an error the cluster answered, an error status or an operation that ended in failure, and for a failure of Virga's own that no observation will undo. `Final(nil)` is nil. A marked error's text is the text of the error it marks, and the mark is found through `fmt.Errorf`'s `%w` and `errors.Join`. The runtime reads it, decision 2.

- [ ] **Step 1: Write the failing tests.**

```go
func TestPlanKeepsOrder(t *testing.T) {
	// Gate g1, Step s1, Wait w1, Step s2, Post p1, Note "n1":
	// Gates() names [g1], Entries() kinds and names [step s1, wait w1, step s2], Posts() names [p1], Notes() ["n1"].
}
func TestValidate(t *testing.T) {
	// a gate and a step both named "a":            nil
	// two steps named "a":                         contains `step a`
	// two waits named "w":                         contains `wait w`
	// a step named "":                             an error
	// a step without Do:                           contains the step's name
	// a wait with Deadline 0:                      contains the wait's name
	// a wait with a Remedy and Stall 0:            contains the wait's name
}
func TestHooks(t *testing.T) {
	// New([x, y, z]) where x and z implement interface{ Greet() string }:
	// Hooks[greeter](p) is [x, z], in that order. A plan of no modules gives none.
}
func TestFinal(t *testing.T) {
	// Final(nil) is nil. Final(errors.New("boom")).Error() is "boom".
	// IsFinal holds for it, for fmt.Errorf("x: %w", it) and for errors.Join(other, it).
	// IsFinal fails for errors.New("boom") and for nil.
}
```

- [ ] **Step 2: Run `go test ./plan/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `plan/plan.go`.**
- [ ] **Step 4: Run `go test ./plan/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `plan: Add plans and their entries`.

---

### Task 2: operation specs and their arguments

**Files:**
- Create: `op/op.go`, `op/args.go`
- Test: `op/op_test.go`

**Interfaces:**
- Consumes: `plan.Plan`, `model.Cluster`, `module.Module`.

```go
// Package op declares operations: a spec, the arguments struct that types it, and the intent to run it.
package op

type Spec[A any] struct {
	Name        string   // "bootstrap", as in virga <module> bootstrap
	Summary     string
	Description string
	Examples    []string // command lines, without indent
	Plan        func(p *plan.Plan, c *model.Cluster, a A)
	TakesPart   func(m module.Module) bool // whether m implements one of the operation's hooks. nil: none does.
}

// New makes the operation of a spec. It panics on a spec or an arguments struct it can't use.
func New[A any](s Spec[A]) *Operation[A]

type Operation[A any] struct{ /* unexported */ }

func (o *Operation[A]) With(a A) Intent
// *Operation[A] implements Definition.

// Definition is an operation as the engine sees it, whatever its arguments.
type Definition interface {
	Name() string
	Summary() string
	Description() string
	Examples() []string
	Args() []Arg // in field order
	TakesPart(m module.Module) bool
	// Parse is the intent of base, the JSON of an earlier intent or nil, with each of values set over it.
	Parse(base json.RawMessage, values map[string][]string) (Intent, error)
}

type Arg struct {
	Name       string
	Help       string
	Positional bool
	List       bool // takes more than one value
	Bool       bool
}

// Intent is an operation with its arguments.
type Intent interface {
	Definition() Definition
	JSON() json.RawMessage // an object keyed by the arguments' names, every argument in it
	Plan(p *plan.Plan, c *model.Cluster)
}

// Owner is a module that owns operations.
type Owner interface {
	Operations() []Definition
}

// Find is the operation named "<module>.<operation>" among the modules.
func Find(modules []module.Module, name string) (Definition, bool)
```

Decisions:
- A field is an argument when it carries `arg:"<name>"`, positional, or `flag:"<name>"`. `help:"..."` is its help. Positionals keep field order.
- Field types: `string`, `bool`, `int`, `[]string`, and any type that implements `encoding.TextUnmarshaler` and `encoding.TextMarshaler`. A `[]string` is a list. A `bool` flag's value is `true` or `false`.
- `New` panics, naming the operation and the field, on: an empty `Name`, a nil `Plan`, an `A` that isn't a struct, an exported field with neither tag or with both, a type outside the list, a name used twice, a positional list that isn't the last positional, a positional `bool`, and a flag named `dry-run`, `yes`, `detach`, `cluster`, `env`, `format` or `help`. Operations are package variables, so the first test of a module finds a bad one.
- `Parse` refuses, naming the argument: a name the struct lacks, in `base` or in `values`, a value that doesn't parse, more than one value for an argument that isn't a list, and a positional that ends up empty. A list given in `values` replaces the list in `base`.
- `JSON` writes every argument, zero values included, with a text type as its text. `Parse(i.JSON(), nil)` gives the same intent.

- [ ] **Step 1: Write the failing tests.**

```go
type args struct {
	Member string   `arg:"member" help:"The member"`
	Force  bool     `flag:"force" help:"Go on anyway"`
	Count  int      `flag:"count"`
	Wipe   []string `flag:"wipe"`
	When   stamp    `flag:"when"` // a text type of the test: "noon" parses, anything else fails
}

func TestArgs(t *testing.T) {
	// Args() is member (positional, help "The member"), force (Bool), count, wipe (List), when, in that order.
}
func TestParse(t *testing.T) {
	// Parse(nil, {member: [node-1], wipe: [a:b, c:d], force: [true]}).JSON() equals
	// {"member":"node-1","force":true,"count":0,"wipe":["a:b","c:d"],"when":""}
}
func TestParseOverBase(t *testing.T) {
	// Parse(that JSON, {wipe: [x:y], count: [3]}): member node-1 and force true are kept, wipe is [x:y], count 3.
}
func TestParseRefuses(t *testing.T) {
	// no member:                      contains "member"
	// {nope: [1]}:                    contains "nope"
	// base {"nope":1}:                contains "nope"
	// {count: [x]}:                   contains "count"
	// {count: [1, 2]}:                contains "count"
	// {when: [dusk]}:                 contains "when"
}
func TestWith(t *testing.T) {
	// With(args{Member: "node-1"}).Plan(p, c) calls the spec's Plan with that struct.
	// Parse(With(a).JSON(), nil).JSON() equals With(a).JSON().
}
func TestNewPanics(t *testing.T) {
	// a field with no tag, one with both, a map field, two flags named "x", a flag named "yes",
	// a positional []string before another positional, a nil Plan, an empty Name: each panics and names the field or the spec.
}
func TestFind(t *testing.T) {
	// a module "cluster" that owns "remove": Find(modules, "cluster.remove") finds it.
	// "cluster.nope", "nope.remove" and "remove" find nothing.
}
```

- [ ] **Step 2: Run `go test ./op/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `op/args.go`,** the reflection over the struct, then `op/op.go`.
- [ ] **Step 4: Run `go test ./op/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `op: Add operation specs and their arguments`.

---

### Task 3: a cluster's identity, what a module keeps, and topology sections

**Files:**
- Modify: `model/model.go`, `module/module.go`, `module/observe.go`, `module/target.go`, `topology/topology.go`
- Modify: `incusos/module.go`, `cluster/module.go` and every test module, for `Observe`'s new parameter
- Test: `model/model_test.go`, `module/observe_test.go`, `topology/topology_test.go`

**Interfaces:**

```go
// model
type Server struct {
	Version     string            `json:"version"`
	Config      map[string]string `json:"config"`
	Address     string            `json:"address"`     // host:port of the server that answered
	Fingerprint string            `json:"fingerprint"` // of the cluster's certificate
}

func (c *Cluster) HasPart(module string) bool

// module
type Module interface {
	// ... as before, but:
	// Observe returns the module's part, given the model built so far and what the module kept, nil when nothing.
	Observe(ctx context.Context, t *Target, c *model.Cluster, kept json.RawMessage) (part any, err error)
}

// Keeper stores what modules keep about one cluster, SPEC 5.5.
type Keeper interface {
	// Load is every module's document, by module name.
	Load(ctx context.Context, cluster string) (map[string]json.RawMessage, error)
	// Save replaces a module's document.
	Save(ctx context.Context, cluster, module string, doc json.RawMessage) error
}

type Target struct {
	// ... as before, and:
	ID      string         // an environment's "env:<name>:<id>", "" for a real cluster
	Keeper  Keeper         // nil keeps nothing
	Earlier *model.Cluster // the run's last whole observation or an operation's recorded model, nil before any
}

// Identity names the cluster in records and kept state.
func (t *Target) Identity(c *model.Cluster) string

// topology
// Section decodes the section of a module into out. found is false when the topology has none.
func (t *Topology) Section(module string, out any) (found bool, err error)
// CheckModules refuses a section whose module isn't among names.
func (t *Topology) CheckModules(names []string) error
```

Decisions:
- `Server.Address` is the host and port of the candidate that answered as a member. `Server.Fingerprint` is `environment.certificate_fingerprint` of its `GET /1.0`.
- `Identity` is `t.ID` when set. Otherwise it is `c.Server.Fingerprint` once the cluster is formed, and `remote:<t.Name>` before.
- `module.Observe` loads the keeper once, after the core and before the modules, with `t.Identity(c)`. A keeper that fails fails the observation with `what the modules kept: <err>`. A module with no document gets nil.
- `Observe` doesn't set `t.Earlier`. The run does, Task 4.
- `Section` marshals `t.Modules[module]` to YAML and decodes it with `KnownFields(true)`, so a field the module's type lacks is an error that names the module. `CheckModules` reports `topology <name> has a section for module <m>, which this binary doesn't have`, sorted by name, the first one.
- `incusos` and `cluster` ignore `kept` in this task. Recorded models keep loading: a `Server` without the two fields decodes with them empty.

- [ ] **Step 1: Write the failing tests.**

```go
// module/observe_test.go
func TestCoreObserverReadsACluster(t *testing.T) {
	// as before, and: Server.Address is the host:port of the node that answered,
	// Server.Fingerprint is the certificate_fingerprint the fake's GET /1.0 gives.
}
func TestIdentity(t *testing.T) {
	// ID "env:lab:1a2b":                              "env:lab:1a2b", whatever the model
	// Name "home", a model with Server.Fingerprint f: f
	// Name "home", a model with no Server:            "remote:home"
}
func TestObserveHandsWhatWasKept(t *testing.T) {
	// a keeper that holds {"m": {"n":1}}, modules m and other:
	// m's Observe gets {"n":1}, other's gets nil, and the keeper was asked once for Identity's name.
	// a keeper that fails: Observe's error contains "what the modules kept".
	// no keeper: every module gets nil.
}

// topology/topology_test.go
func TestSection(t *testing.T) {
	// Reference(), "cluster", into struct{ Pools []struct{ Name, Driver string; Drives []string } }:
	// found, one pool {data zfs [data]}.
	// the same into struct{ Pools []struct{ Name string } }: an error that contains "cluster".
	// "linstor": not found, no error.
}
func TestCheckModules(t *testing.T) {
	// Reference() with ["incusos"]:            an error that contains "cluster"
	// Reference() with ["incusos", "cluster"]: nil
}

// model/model_test.go
func TestHasPart(t *testing.T) // false before SetPart("m", ...), true after
```

- [ ] **Step 2: Run `go test ./model/ ./module/ ./topology/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement,** then give every `Observe` in the repository its fourth parameter: `incusos`, `cluster`, and the test modules in `module`, `runtime` and `cli`.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `model: Add the server's address and fingerprint`, `topology: Decode a module's section`, then `module: Hand each observer what its module kept`. The last one changes the interface, so it carries the modules' and the test modules' one-line changes with it.

---

### Task 4: carrying out a plan

**Files:**
- Modify: `runtime/wait.go`, `runtime/run.go`
- Create: `runtime/operate.go`
- Modify: `test/system/cli_test.go` (`runtime.Wait` becomes `plan.Wait`)
- Test: `runtime/wait_test.go`, `runtime/operate_test.go`

**Interfaces:**
- Consumes: `plan.Plan`, `plan.Step`, `plan.Wait`, `plan.Action`, `op.Intent`, `module.Target.Identity`, `module.Keeper`.

```go
// runtime/wait.go: runtime.Wait the type is gone, plan.Wait replaces it.
func (r *Run) Wait(ctx context.Context, w plan.Wait) error

// ErrStalled means a wait's remedy ran and its report still didn't change.
var ErrStalled = errors.New("the wait's remedy changed nothing")

// runtime/operate.go
// ErrRefused means an operation was refused before it changed anything.
var ErrRefused = errors.New("refused, nothing changed")

// Request is one run of an operation.
type Request struct {
	Name    string    // "cluster.bootstrap"
	Intent  op.Intent
	DryRun  bool
	Yes     bool
	Confirm func(prompt string) (bool, error) // nil when stdin isn't a terminal
	Resume  string                            // the record to go on with, Task 5. "" starts one.
}

// Operate observes, plans, refuses on a failed gate and carries the plan out.
func (r *Run) Operate(ctx context.Context, q Request) error

// run.go
func (r *Run) Observe(ctx context.Context) (*model.Cluster, error) // now also sets the target's Earlier
```

Decisions:
- **The order of a first run:** observe, build the plan with `plan.New(r.modules)` and `q.Intent.Plan`, `Validate` it, evaluate every gate on that model, print the notes, then the listing and the confirmation where decision 7 says, then the entries in order, then the postconditions.
- **Gates.** Every gate is evaluated and printed, `gate <name>: ok` or `gate <name>: refused, <reason>`. With any refused, `Operate` returns an error that wraps `ErrRefused` and joins every reason.
- **The listing** is one line per entry in plan order, then one per postcondition: `step <name>: to do` or `step <name>: done already`, asked of the model the gates saw, `wait <name>: to do`, `post <name>: to check`. Before it comes `plan <operation> on <target>: <n> nodes` for an environment and `plan <operation> on <remote>: <address>, certificate <fingerprint>, <n> members` for a real cluster, with `not formed yet, <n> nodes` in place of the rest when the model has no `Server`.
- **The confirmation** is for a target that isn't `Virtual`, and never for `DryRun`. With `Yes` nothing is asked. With `Confirm` nil the operation is refused: `changing the real cluster <remote> needs a confirmation and stdin isn't a terminal. Pass --yes`. Otherwise `Confirm("Type yes to run this on <remote>: ")`, and false refuses with `not confirmed`.
- **A step with a `Done`:** `Done` is asked of the newest model. A model is the newest until a `Do` or a wait ran after it, then the runtime observes again. When it holds the step prints `done already`. Otherwise `Do` runs, and what it returns decides what comes next, decision 2:
  - nil: `Done` is asked of a fresh observation at once and then every interval until the step's deadline. When it holds the step is `done`. When it never holds the step failed with `didn't take effect within <deadline>: <the last report>`.
  - an error that `plan.IsFinal`: the step failed with it at once. `Done` isn't asked and nothing is observed for it.
  - any other error: the answer was lost. The error goes to the run's log and `Done` is asked as after nil. When it holds the step is `done`. When it never holds the step failed with `Do`'s error.
- **A step without a `Done`** fails when `Do` does, and is `done` otherwise.
- **`Action`:** `Target` is the run's, `Say` prints a line of kind `step`, `Keep` marshals the document and saves it with the target's keeper under the identity of the first model. Without a keeper `Keep` returns an error that says the target keeps nothing. Every error of `Keep` is marked with `plan.Final`, since no observation undoes a document that wasn't saved, so a step whose keeping failed fails and says so, and isn't `done` with the loss only in the log.
- **A wait** is `r.Wait`. **Postconditions** are one `plan.Wait` named `postconditions`, 5 minutes, whose check joins every failing postcondition as `<name>: <reason>`. When it holds each prints `post <name>: ok`.
- **The remedy.** When a wait's report has been the same for `Stall`, the remedy's `Do` runs once, printed as `wait <name>: remedy <step name>`. When the report is still the same `Stall` after it returned, the wait fails with `ErrStalled`, the last report and the diagnosis. A report that changes at any time starts the stall period again, before the remedy only.
- **`DryRun`** returns nil after the listing. It runs no `Do`, saves nothing and writes no record.
- **Events** are of kind `plan`, `gate`, `note`, `step`, `wait` and `post`. Task 5 adds the kind `operation`.
- **A failure after the first entry started** returns the entry's error. Task 5 adds the record and the two commands to the message.

- [ ] **Step 1: Write the failing tests.** The tests share a module whose part is a copy of a map the steps change:

```go
// world is the test's cluster: what Observe reports and what a step's Do changes.
type world struct{ /* a locked map[string]bool, and a count of observations */ }
// worldModule{w} observes a copy of the map as its part. is("k") is the check that the part has k.
// set("k") is a Do that sets k. The target is &module.Target{Name: "lab", Virtual: true}.

func TestOperateRunsInOrder(t *testing.T) {
	// gates g1, g2, step a (Done is("a")), wait w (is("a")), step b (no Done), post p (is("b")):
	// nil, the world has a and b, and the printed lines are in this order:
	// "gate g1: ok", "gate g2: ok", "step a: done", "wait w: done", "step b: done", "post p: ok".
}
func TestGatesAllRunBeforeAnyStep(t *testing.T) {
	// g1 fails "one", g2 holds, g3 fails "three", a step that would set a:
	// errors.Is(err, ErrRefused), the text has "one" and "three", three gate lines were printed, a isn't set.
}
func TestStepAlreadyDone(t *testing.T)   // the world has a: "step a: done already", and a's Do never ran
func TestDoThatChangesNothing(t *testing.T) {
	// Do returns nil and sets nothing, Deadline 100 ms, the interval at 10 ms:
	// the error contains "didn't take effect" and the check's report. The next step never ran.
}
func TestDoThatFailsAfterItsChange(t *testing.T) // Do sets a and returns "connection reset", unmarked: the step is done, the run's log has "connection reset"
func TestDoWhoseAnswerIsLost(t *testing.T) {
	// Do returns "connection reset", unmarked, and sets nothing, Deadline 100 ms:
	// the step fails no sooner than the deadline, the error contains "connection reset", not "didn't take effect".
}
func TestDoThatTheClusterRefuses(t *testing.T) {
	// Do returns fmt.Errorf("join: %w", plan.Final(errors.New("boom"))), Deadline a minute:
	// the step fails within a second with "boom", the world counts no observation after Do, the next step never ran.
	// The same with a Do that sets a first: the step fails all the same.
}
func TestStepWithoutDone(t *testing.T)           // Do "boom": the step fails at once with "boom". Do nil: done.
func TestDryRun(t *testing.T) {
	// the world has a: the output has "step a: done already", "step b: to do", "wait w: to do", "post p: to check"
	// and a "plan ... on lab: 0 nodes" line. No Do ran and Keep was never called.
}
func TestNotesPrint(t *testing.T)                // a plan's note prints as "note <text>" after the gates
func TestInvalidPlanFails(t *testing.T)          // two steps of one name: an error that isn't ErrRefused, before any gate line
func TestRealClusterNeedsConfirmation(t *testing.T) {
	// a target that isn't Virtual, fake nodes as its Entries:
	// Confirm nil, Yes false:        ErrRefused, the text contains "--yes", nothing ran
	// Confirm returns false:         ErrRefused, the prompt contained the target's name, nothing ran
	// Confirm returns true:          done, and the plan line has the address, the fingerprint and "3 members"
	// Yes true, Confirm nil:         done, Confirm unused
	// DryRun, Confirm nil:           nil, nothing asked, nothing ran
}
func TestKeep(t *testing.T) {
	// a step's Do calls a.Keep("m", struct{N int}{1}): the keeper got Save(identity, "m", {"N":1}).
	// without a keeper: Keep's error says the target keeps nothing.
	// a keeper whose Save fails "disk full": Keep's error contains it and plan.IsFinal holds for it.
	// A step whose Do sets a and returns that error fails with "disk full", though its Done is("a") would hold.
}
func TestPostconditionsWait(t *testing.T)        // p holds at its third observation: done. Never, postDeadline at 100 ms: ErrTimeout, "p:" in the report.

// runtime/wait_test.go
func TestWaitRunsItsRemedy(t *testing.T) {
	// the check reports "stuck" until the remedy's Do ran, then holds. Stall 50 ms, interval 10 ms:
	// done, the remedy ran once, and "wait w: remedy unstick" was printed.
}
func TestWaitWhoseRemedyChangesNothing(t *testing.T) // errors.Is(err, ErrStalled), the remedy ran once, the diagnosis was printed
func TestWaitRestartsTheStall(t *testing.T)          // reports "one" then "two" then holds, each for less than Stall: the remedy never ran
```

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Move `Wait` to `plan.Wait`** in `runtime/wait.go` and its callers, and add the remedy.
- [ ] **Step 4: Implement `runtime/operate.go`.** Export a `SetPostDeadline(t, d)` beside `SetInterval` in `runtime/export_test.go`.
- [ ] **Step 5: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go vet -tags system ./test/system/` compiles too.
- [ ] **Step 6: Commit** `runtime: Wait on a plan's wait, with its remedy`, `runtime: Carry out a plan`, then `tests: Wait with plan.Wait`. The first changes a type the system tests use, so if `just check` builds them with the tag, fold the third into the first.

---

### Task 5: operation records and resuming

**Files:**
- Create: `runtime/record.go`
- Modify: `runtime/operate.go`
- Test: `runtime/record_test.go`, `runtime/operate_test.go`

**Interfaces:**
- Consumes: `Request.Resume`, `module.Target.Identity`, `model.Codec`.

```go
// Status is where an operation's record stands.
type Status string

const (
	Unfinished Status = "unfinished"
	Done       Status = "done"
	Abandoned  Status = "abandoned"
)

// ErrNoRecord means no operation has that id.
var ErrNoRecord = errors.New("no operation has that id")

// Record is one operation: what ran, on which cluster, with which arguments, and how it stands.
type Record struct {
	ID        string            `json:"id"`        // as a run's id
	Operation string            `json:"operation"` // "cluster.bootstrap"
	Cluster   string            `json:"cluster"`   // Target.Identity
	Target    string            `json:"target"`    // the environment's name or the remote's
	Virtual   bool              `json:"virtual"`
	Args      []json.RawMessage `json:"args"`      // one per run, the last is the current
	Runs      []string          `json:"runs"`      // the id of each run
	Status    Status            `json:"status"`
	Failure   string            `json:"failure,omitempty"` // how the last run ended, "" when it's running or done
	Started   time.Time         `json:"started"`
	Ended     time.Time         `json:"ended"`             // zero while unfinished
	Host      string            `json:"host,omitempty"`    // of the process running it, "" when none is
	PID       int               `json:"pid,omitempty"`
}

// Outcome is one line of a record's log.
type Outcome struct {
	Time    time.Time `json:"time"`
	Run     string    `json:"run"`
	Kind    string    `json:"kind"`    // "gate", "step", "wait", "post"
	Name    string    `json:"name"`
	Outcome string    `json:"outcome"` // "ok", "skipped", "done", "failed"
	Message string    `json:"message,omitempty"`
}

// Records are the operation records of this machine, <state>/virga/operations.
type Records struct{ /* unexported */ }

func OpenRecords(stateDir string) *Records // "" is StateDir()

func (s *Records) List() ([]Record, error)                                        // newest first
func (s *Records) Get(id string) (Record, error)                                  // wraps ErrNoRecord
func (s *Records) Model(id string, codec model.Codec) (*model.Cluster, error)
func (s *Records) Log(id string) ([]Outcome, error)
func (s *Records) Unfinished(cluster string) (*Record, error)                     // nil when the cluster has none
func (s *Records) Abandon(id string) error
func (s *Records) Delete(id string) error

func (r *Run) Records() *Records
```

Decisions:
- A record is the directory `<state>/virga/operations/<id>/` with `record.json`, `model.json`, the model the plan was built from, and `log.jsonl`, an `Outcome` per line. The id has a run id's form.
- `record.json` is written to a temporary file in the directory and renamed over. `log.jsonl` is appended a whole line at a time. `Log` ignores a last line that doesn't end in a newline or doesn't parse, and fails on any other.
- **A first run** is refused, `ErrRefused`, when `Unfinished(identity)` has a record: `<target> has the unfinished operation <id>, <operation>. Go on with virga operation resume <id>, or give it up with virga operation abandon <id>`. A `DryRun` isn't refused and prints that as a note.
- **The record is created after the gates and the confirmation passed,** before the first entry, as `Unfinished` with this process's host and PID. A refused operation leaves none.
- **Every return of `Operate` after that** clears `Host` and `PID`. Done sets `Status` and `Ended` and prints `operation <id>: done`. A failure sets `Failure`, and its error ends with `Operation <id> is unfinished. Go on with virga operation resume <id>, or give it up with virga operation abandon <id>`.
- **A resume**, `Request.Resume` set, is refused with `ErrRefused` when: no record has the id, its status isn't `Unfinished`, its `Cluster` isn't the identity of the target as it is observed now, or its `Host` is this host and its `PID` is a process that exists. A record held on another host is refused too and names that host.
- **A resume rebuilds the plan** from `Model(id)` and `q.Intent`, sets the target's `Earlier` to that model, observes the live cluster, evaluates every gate on the live model, prints the notes and the listing, asks for the confirmation on a real cluster, appends the intent's JSON to `Args` and the run to `Runs`, and walks every entry.
- **On a resume a step without a `Done`** is skipped, `done already`, when the log has it as `done` in an earlier run. Every wait runs again. Every step with a `Done` asks it, as in a first run. The listing uses the same rules.
- `Abandon` sets `Abandoned` and `Ended` on an unfinished record and is a no-op on any other. `Delete` refuses an unfinished record and names `virga operation abandon <id>`.
- `Model` fails with the module named when the recording has a part the codec lacks, which `model.Decode` already does.

- [ ] **Step 1: Write the failing tests.**

```go
// runtime/record_test.go
func TestRecordIsWritten(t *testing.T) {
	// after TestOperateRunsInOrder's run: Records().List() has one record, Done, Operation as requested,
	// Cluster the target's identity, one Args, one Runs, Host "" and PID 0.
	// Log(id) has the gates as "ok" and the steps as "done", in plan order. Model(id) decodes and has the module's part.
	// The run's last line is "operation <id>: done", and the record's directory holds its three files and no other.
}
func TestRefusedLeavesNoRecord(t *testing.T) // a failed gate, a refused confirmation and a dry run: List() is empty
func TestLogSurvivesAKill(t *testing.T) {
	// log.jsonl with two whole lines and `{"time":"2026` after them: Log gives the two.
	// the broken text as the first of three lines: an error.
}
func TestUnfinished(t *testing.T) // records of two clusters, one unfinished each: Unfinished(a) is a's, Unfinished("c") is nil
func TestAbandonAndDelete(t *testing.T) {
	// Delete(an unfinished id): an error that contains "virga operation abandon".
	// Abandon, then Get: Abandoned with Ended set. Delete: the directory is gone. Get: ErrNoRecord.
}

// runtime/operate_test.go
func TestFailedOperationIsUnfinished(t *testing.T) {
	// step a done, step b's Do fails with plan.Final "boom": the error contains "boom" and "virga operation resume <id>".
	// The record is Unfinished, its Failure contains "boom", and its log has a done and b failed.
}
func TestSecondOperationIsRefused(t *testing.T) {
	// after that: another Operate is ErrRefused and names resume and abandon with the id.
	// The same with DryRun: nil, and a note names the id.
}
func TestResume(t *testing.T) {
	// after that, b's Do fixed, Request{Resume: id}:
	// "step a: done already", "step b: done", the record is Done with two Args and two Runs.
}
func TestResumeSkipsWhatTheRecordSaysRan(t *testing.T) {
	// steps a and b without a Done, c fails. On the resume a's and b's Do don't run again, c's does.
}
func TestResumeBuildsFromTheRecordedModel(t *testing.T) {
	// the plan function adds step "x" only when the model lacks x. The first run's x succeeds and y fails.
	// On the resume the plan still has x, shown "done already".
}
func TestResumeEvaluatesGatesLive(t *testing.T) {
	// a gate that held at the first run fails on the live world at the resume: ErrRefused, nothing ran, the record stays Unfinished.
}
func TestResumeTakesNewArguments(t *testing.T) // the resume's intent differs: the plan follows it, and the record keeps both Args
func TestResumeRefuses(t *testing.T) {
	// an id no record has:                          ErrRefused, contains the id
	// a Done record, an Abandoned record:           ErrRefused, contains the status
	// a record of another cluster:                  ErrRefused, contains both targets' names
	// PID os.Getppid() on this host:                ErrRefused, contains the PID
	// Host "elsewhere":                             ErrRefused, contains "elsewhere"
	// the PID of a child that has exited:           the resume runs
	// model.json with a part "gone":                an error that contains "gone"
}
```

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `runtime/record.go`,** then the record and the resume in `runtime/operate.go`.
- [ ] **Step 4: Run `go test ./runtime/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `runtime: Record operations and resume them`.

---

### Task 6: where kept state lives, and the rest of the run's log

**Files:**
- Create: `env/keep.go`, `runtime/keep.go`
- Modify: `runtime/target.go`, `runtime/run.go`, `runtime/wait.go`, `substrate/host.go`, `substrate/machine.go`, `cli/cli.go`, `cli/env.go`
- Test: `runtime/keep_test.go`, `runtime/target_test.go`, `test/system/env_test.go`, `test/system/cli_test.go`

**Interfaces:**
- Consumes: `module.Keeper`, `module.Target.ID`.

```go
// env/keep.go
// Keeper stores what modules keep on the environment's project, user.virga.kept.<module>.
func (e *Env) Keeper() module.Keeper

// runtime/keep.go
// FileKeeper stores what modules keep about real clusters, <state>/virga/clusters/<cluster>/<module>.json.
func FileKeeper(stateDir string) module.Keeper // "" is StateDir()

// runtime/run.go
func (r *Run) Transport(next http.RoundTripper) http.RoundTripper // logs each request, as the target's Wrap does
func (r *Run) Log(lines ...string)                                // writes lines to the run's log with one time

// substrate/host.go
// Trace is where a host reports what it does: its requests, its agent commands and its console reads.
type Trace struct {
	Wrap func(http.RoundTripper) http.RoundTripper
	Note func(lines ...string)
}

func (h *Host) SetTrace(t Trace) error
```

Decisions:
- The environment's keeper ignores the cluster name, the project is the cluster. `Load` reads the project's keys and cuts the prefix `user.virga.kept.`. `Save` sets the one key. A nil or empty document sets it to `""`, which Incus removes.
- `ForEnv` sets `ID` to `env:<name>:<id>` and `Keeper` to the environment's. `ForRemote` sets `Keeper` to `FileKeeper("")`.
- `FileKeeper` writes `<module>.json` through a temporary file, with directories of mode `0700` and files of `0600`. `Load` of a cluster with no directory is an empty map.
- `SetTrace` wraps the transport of the client `GetHTTPClient` returns, which is the unix socket's for the `virga` remote, so every request the host sends from then on reaches `Wrap`. Projects and machines made from the host share its client and its trace.
- `Machine.Exec` notes `agent <node>: <argv>`, with the error after it when there is one, then its output indented by two spaces. `Machine.ConsoleLog` notes `console <node>: <n> bytes`. `runtime`'s diagnosis stops logging the agent commands itself, so each is logged once.
- `cli`: `hostRun` and `a.start` call `SetTrace(substrate.Trace{Wrap: r.Transport, Note: r.Log})` on the host once the run has started. A run on an environment starts after the environment was opened, since its target comes from it, so the requests that open it aren't in the log.
- `virga env delete` abandons the environment's unfinished operation, read with `Records.Unfinished("env:<name>:<id>")` before the delete, and says `abandoned the unfinished operation <id>, <operation>`. An environment `env.Open` refuses, for its schema, is deleted without that.

- [ ] **Step 1: Write the failing unit tests.**

```go
// runtime/keep_test.go
func TestFileKeeper(t *testing.T) {
	// Load of a cluster never saved: an empty map, no error.
	// Save("f1", "incusos", {"pools":[]}), Load("f1"): {"incusos": that}. Load("f2"): empty.
	// The file is <dir>/clusters/f1/incusos.json with mode 0600.
}

// runtime/target_test.go
func TestForRemoteKeepsInFiles(t *testing.T) // ForRemote's target has a Keeper and an empty ID

// runtime/run_test.go
func TestRunTransportAndLog(t *testing.T) {
	// a request through r.Transport(...) is in the log as "<method> <url> <status> <duration>".
	// r.Log("agent node-1: uname", "  Linux") writes both lines with one time.
}
```

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement** the two keepers, the trace and the wiring in `cli`.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Add the system tests.**

```go
// test/system/env_test.go
func TestEnvKeeps(t *testing.T) {
	// an environment of one node, not installed. k := runtime.ForEnv(e).Keeper.
	// Load: empty. Save("", "incusos", {"pools":[]}), then Load: {"incusos": {"pools":[]}}.
	// The project has user.virga.kept.incusos. Save("", "incusos", nil), then Load: empty.
	// ForEnv(e).ID is "env:" + e.Name + ":" + e.ID.
}

// test/system/cli_test.go, at the end of create: the log of the run env create printed, the newest under
// $XDG_STATE_HOME/virga/runs, has a line that contains "/1.0/instances", one that contains "agent node-1: journalctl"
// and one that contains "console node-1: ".
```

- [ ] **Step 6: Run `just system -run 'TestEnvKeeps|TestCLI'`.** Expected: PASS in about four minutes.
- [ ] **Step 7: Commit** `substrate: Trace the host's requests, agent commands and console reads`, `env: Keep what modules keep on the project`, `runtime: Keep a real cluster's kept state in files`, `cli: Log the host's side of a run and abandon a deleted environment's operation`, then `tests: Check kept state and the host's side of the log`.

---

### Task 7: operations and checks on the command line

**Files:**
- Modify: `go.mod`, `go.sum`, `virga.go`, `cli/cli.go`, `cli/env.go`
- Create: `cli/operation.go`, `cli/records.go`
- Test: `cli/operation_test.go`, `cli/records_test.go`, `cli/cli_test.go`

**Interfaces:**
- Consumes: `op.Owner`, `op.Definition`, `op.Find`, `runtime.Request`, `runtime.Records`, `runtime.ErrRefused`, `topology.CheckModules`.

```go
// cli.Config gains:
//   Confirm asks a yes-or-no question at the terminal. nil when stdin isn't one.
Confirm func(prompt string) (bool, error)
```

Decisions:
- **`virga.Run`** sets `Confirm` when `term.IsTerminal(int(os.Stdin.Fd()))`: it prints the prompt to stderr, reads one line from stdin and answers whether it is `yes`.
- **A module is a noun** when it owns operations or has checks: `virga <module>`, whose summary is `Operations and checks of the <module> module`. Under it, a command per operation by its name and a command per check by its name without the `<module>.` prefix.
- **Refused at start with exit code 2:** a module named `status`, `model`, `env`, `release`, `operation`, `help` or `completion`, a module with an operation and a check of one name, and a topology section of a module the binary lacks, by `CheckModules`.
- **An operation's command.** Positionals are `<name>` in `Use`, in order, a list as `<name>...`. A flag per other argument: a `Bool` as a bool flag, a `List` as a string array, the rest as a string. The values of the flags that were set and of the positionals go to `Parse(nil, values)`. It also has `--dry-run` and `--yes`. A `Parse` error is a usage error.
- **Its help** is the spec's description, then `Modules that take part: <names>` in module order or `No other module takes part.`, then the exit codes: `0 done`, `1 failed, and left unfinished for virga operation resume`, `2 refused with nothing changed`. Its examples are the spec's.
- **An operation on an environment** takes the environment's lock with the command's path as its command, unless it is a dry run, and releases it when `Operate` returns. A lock taken over from a dead process says so, as `env delete` does.
- **A check's command** takes no argument. It observes once and prints `ok    <name>` or `fail  <name>: <reason>`, in `json` and `yaml` the result's document. It exits 0 when the check holds and 1 when it doesn't, with nothing on stderr. Its help says so.
- **Exit codes:** an error that wraps `runtime.ErrRefused` exits 2.
- **`virga operation`** takes no `--cluster` and no `--env`, as `virga env` doesn't: a record names its target.
  - `list`: columns `ID` (`i`), `OPERATION` (`o`), `TARGET` (`t`), `STATUS` (`s`), `STARTED` (`S`), newest first, with `-c` and every format.
  - `show <id>`: the record as YAML or JSON.
  - `log <id>`: a line per outcome, `<time> <kind> <name>: <outcome>, <message>`, or the outcomes' document in `json` and `yaml`.
  - `resume <id> [flags]`: cobra's flag parsing is off for it. It reads the record, finds its operation with `op.Find`, and parses the rest with a flag set of the operation's flags, `--yes`, `--dry-run` and `--format`. It builds the intent with `Parse(the record's last Args, the flags that were set)`, opens the record's target, the environment by its name or the remote by its name, and runs `Operate` with `Resume`. A positional after the id is a usage error.
  - `abandon <id>`: says `operation <id> is abandoned`, or that it had ended already.
  - `delete <id>`: refuses an unfinished one.
- A record whose operation the binary lacks refuses `resume` with exit code 2: `this binary has no operation <name>, the record was made with another set of modules`.

- [ ] **Step 1: Write the failing tests.** They use the fake cluster `lab(t)` of `cli/cli_test.go` behind `--cluster lab` and a module `ops` of the test:

```go
// ops observes a copy of a map the test holds, as runtime's world does. It owns:
//   mark <key> [--fail] [--also <key>...]   gate "key isn't blocked": refuses the key "blocked".
//                                           step "mark <key>": sets it, Done is that it's set. With --fail, a step "fail" without a Done that fails.
//                                           step "mark <k>" for each --also. post "<key> is marked".
// and has the checks ops.fine, which holds, and ops.broken, which reports "it is broken".

func TestOperationNeedsYesOnARealCluster(t *testing.T) {
	// ops mark a --cluster lab, Confirm nil: exit 2, stderr contains "--yes", the map is empty, operation list is empty.
	// --yes: exit 0, a is set, stdout has the plan line with lab, an address of the fake, its fingerprint and "3 members".
}
func TestOperationConfirms(t *testing.T)  // Confirm false: exit 2. Confirm true: exit 0, and the prompt named lab.
func TestOperationDryRun(t *testing.T)    // --dry-run, Confirm nil: exit 0, "step mark a: to do", nothing set, no record
func TestOperationRefused(t *testing.T)   // ops mark blocked --yes: exit 2, stderr contains "blocked", no record
func TestOperationUsage(t *testing.T)     // ops mark: exit 2, stderr contains "key" and "--help". ops mark a --nope: exit 2.
func TestOperationFailsAndResumes(t *testing.T) {
	// ops mark a --fail --yes: exit 1, stderr contains "virga operation resume". The id is in operation list --format csv, unfinished.
	// ops mark b --yes: exit 2, stderr names resume and abandon with the id.
	// operation resume <id> --fail=false --also c --yes: exit 0, a and c are set.
	// operation show <id>: status done and two documents under args. operation log <id> has "step mark a: done".
}
func TestResumeRefusesOnTheCommandLine(t *testing.T) {
	// operation resume nope: exit 2. operation resume <a done id> --yes: exit 2.
	// operation resume <id> extra: exit 2, a usage error.
	// a record whose operation is "gone.mark": exit 2, stderr contains "gone.mark".
	// a resume without --yes and Confirm nil: exit 2, stderr contains "--yes".
}
func TestAbandonAndDelete(t *testing.T)   // delete of an unfinished id: exit 2. abandon: 0. delete: 0. show: exit 2, no operation has that id.
func TestChecks(t *testing.T) {
	// ops fine --cluster lab:   exit 0, stdout "ok    ops.fine\n"
	// ops broken --cluster lab: exit 1, stdout "fail  ops.broken: it is broken\n", stderr empty
	// ops broken --format json: exit 1, stdout is {"name":"ops.broken","holds":false,"reason":"it is broken"}
}
func TestNounsAreRefused(t *testing.T) {
	// a module named "env":                               exit 2, stderr contains "env"
	// a module with an operation "fine" and a check "<module>.fine": exit 2, stderr contains "fine"
	// a topology with modules.linstor:                    exit 2, stderr contains "linstor"
}
func TestOperationHelp(t *testing.T) {
	// ops mark --help has the summary, the description, the examples, "--also", "--dry-run", "--yes",
	// "No other module takes part." and the three exit codes.
	// With a second module for which TakesPart is true: "Modules that take part: <its name>".
}
```

`TestHelpIsComplete` in `cli/cli_test.go` gains the `operation` group and its six commands.

- [ ] **Step 2: Run `go test ./cli/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Make `golang.org/x/term` a direct dependency.** `go get golang.org/x/term`, use it in `virga.go`, `go mod tidy`, and commit `go.mod` and `go.sum` alone first.
- [ ] **Step 4: Implement `cli/operation.go` and `cli/records.go`,** and the three refusals at the start of `cli.Run`.
- [ ] **Step 5: Run `go test ./cli/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 6: Commit** `go.mod: Add golang.org/x/term`, `cli: Add operations and checks as commands`, then `cli: Add virga operation`.

---

### Task 8: the incusos module's storage part

**Files:**
- Create: `incusos/storage.go`
- Modify: `incusos/state.go`, `incusos/module.go`, `incusos/client.go`
- Test: `incusos/storage_test.go`, `incusos/module_test.go`, `incusos/client_test.go`

**Interfaces:**
- Consumes: `plan.Plan`, `plan.Step`, `plan.Action`, `plan.Final`, `module.Target.Earlier`, `Observe`'s `kept`.
- Produces, for Tasks 9 and 10:

```go
// IncusVolume is the volume a pool gets for Incus.
const IncusVolume = "incus"

// PoolSpec is a local pool of one node: an IncusOS pool on drives, with a volume for Incus.
type PoolSpec struct {
	Name   string
	Type   string      // an IncusOS pool type, "zfs-raid0"
	Drives []DriveSpec
}

// DriveSpec is a drive by the topology's name and by its id on the node.
type DriveSpec struct {
	Name string
	ID   string // "/dev/disk/by-id/..."
}

// DriveID is where a drive of the topology is on a node: by the id hardware gives it, or on a virtual node by its device's name.
func DriveID(virtual bool, d topology.Drive) string

// StorageGates adds the drive rule for every drive of pools on node, and a note for a kept drive that looks free.
func StorageGates(p *plan.Plan, c *model.Cluster, node string, pools []PoolSpec)

// StorageSteps adds, for each pool: a wipe of each of its drives that wipe names, the pool and its volume for Incus.
func StorageSteps(p *plan.Plan, c *model.Cluster, node string, pools []PoolSpec, wipe []string)

// Kept is what the module keeps: the pools Virga created, by node and drive.
type Kept struct {
	Pools []KeptPool `json:"pools"`
}

type KeptPool struct {
	Node  string `json:"node"`
	Drive string `json:"drive"` // the topology's name
	Pool  string `json:"pool"`
}

// State gains: Kept Kept `json:"kept"`
```

Decisions:
- `DriveID` is `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_<name>` on a virtual node and `/dev/disk/by-id/<id>` otherwise.
- **The gate** `drive <node>:<drive>`, one per drive, is the drive rule of SPEC 6.3 on what the node reports for the drive's id:
  - the node wasn't read: `<node> doesn't answer: <reason>`
  - no drive of that id: `<node> has no drive <id>`
  - `boot`: `<node>'s drive <drive> boots the node, and a boot drive is never wiped. Take it out of pool <pool>`
  - `member_pool` is another pool: `<node>'s drive <drive> belongs to pool <other>. Delete that pool on the node, or take the drive out of pool <pool>`
  - `member_pool` is this pool, or empty: it passes.
- **The note,** for a drive whose `member_pool` is empty and which `Kept` lists for that node: `<node>'s drive <drive> looks free, but Virga created pool <pool> on it before. A reinstalled node can't open that pool. Import it with its key, POST /1.0/system/storage/:import-pool, or pass --wipe <node>:<drive>`.
- **The steps,** per pool, in this order:
  - `wipe <node>:<drive>`, for each drive in `wipe` by the topology's name, only when the model shows the drive free. `Do` reads `GET /1.0/system/storage` first. When the drive's `member_pool` there is the pool being created, it sends nothing, says `<node>'s drive <drive> is in pool <pool> already, not wiped` and returns nil. Otherwise `POST /1.0/system/storage/:wipe-drive` with the id and `secure_wipe` false, and what the node answers is the step's. No `Done`.
  - `create pool <pool> on <node>`. `Do` reads `GET /1.0/system/storage` and sends its `config` back by `PUT` with `pools` set to this one pool: its name, its type and its drives' ids. Then it keeps the node's drives for this pool, added to the `Kept` of the planning model without doubles, and says `save the recovery key of pool <pool> on <node>, GET /1.0/system/security shows it under pool_recovery_keys`. `Done`: the node's pools have one of that name.
  - `create volume <pool>/incus on <node>`. `POST /1.0/system/storage/:create-volume` with `pool`, `name` `incus` and `use` `incus`. `Done`: that pool has a volume `incus`.
- **A pool that fails to be created** on drives that looked free fails with the node's answer and then: `A drive may hold a pool from before a reinstall, which the node can't open. Import it with its key, POST /1.0/system/storage/:import-pool, or resume with --wipe <node>:<drive>`, naming each of the pool's drives. No error text of IncusOS is parsed. The node's answer keeps its mark under the advice, so the step fails with both at once and not after its deadline.
- **Why the wipe reads first.** A resume plans from the recorded model, where the drive is still free, and it may add `--wipe` for a drive whose pool an earlier run already created. IncusOS refuses to wipe a drive that is in a pool, and a resume can't drop a `--wipe` it was given, so without the read that operation could only be abandoned. The listing of such a resume still shows the step as `to do`.
- **`Client.Do` marks what a node answered.** An error status from a hop that answers for the node is returned marked with `plan.Final`, so a step of this module fails at once on it, decision 2. An error of the connection, a status of a hop that doesn't answer for the node and `no route answers` stay unmarked.
- A step's client is `NewClient(a.Target, endpoint(a.Target, c, node))` with `c` the model the plan was built from.
- **The observer** decodes `kept` into `State.Kept`. A document that doesn't parse fails the observation with `what incusos kept: <err>`.
- **A real node's fallback route.** `endpoint` gives a node of a target that isn't `Virtual` a `Fallback` when `t.Earlier` has the module's part and that node's listener there has an address: the node's host with the port of that address. SPEC 6.2's third route then works from a run's second observation on, and from the first of a resume.

- [ ] **Step 1: Write the failing tests.** `installed(drives ...Drive)` is a hand-built model of one virtual node `node-1`, read and ready, with the part of this module. `data` is the reference pool: `PoolSpec{Name: "data", Type: "zfs-raid0", Drives: [{data, DriveID(true, {Name: "data"})}]}`.

```go
func TestDriveID(t *testing.T) {
	// virtual, {Name: data}:                  /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data
	// real, {Name: data, ID: nvme-abc}:       /dev/disk/by-id/nvme-abc
}
func TestDriveRule(t *testing.T) {
	// the gate "drive node-1:data" on a model whose drive is:
	// free:                                   holds
	// member_pool "data":                     holds
	// boot:                                   fails, contains "boots the node"
	// member_pool "other":                    fails, contains "belongs to pool other"
	// absent:                                 fails, contains the id
	// and with the node unread:               fails, contains "doesn't answer"
}
func TestStorageSteps(t *testing.T) {
	// free drive, no wipe:        step names [create pool data on node-1, create volume data/incus on node-1]
	// free drive, wipe [data]:    [wipe node-1:data, create pool data on node-1, create volume data/incus on node-1]
	// wipe [other]:               no wipe step
	// boot drive, wipe [data]:    no wipe step
	// drive in pool data already, wipe [data]: no wipe step, and the pool step's Done holds on that model
	// the pool with a volume incus: the volume step's Done holds
}
func TestCreatePoolSendsTheConfigBack(t *testing.T) {
	// a fake node whose GET storage has scrub_schedule "0 4 * * 0" and one device rule:
	// the PUT's config has both, and pools is exactly [{name data, type zfs-raid0, devices [the id]}].
	// Keep got ("incusos", Kept{Pools: [an earlier entry of the model, {node-1 data data}]}).
	// Say got a line that contains "pool_recovery_keys".
}
func TestCreatePoolFailureOffersBothWaysOut(t *testing.T) {
	// PUT answers 500 "is part of potentially active pool": the error contains that text, ":import-pool" and "--wipe node-1:data",
	// and plan.IsFinal holds for it.
}
func TestWipe(t *testing.T) {
	// the plan is built from a model whose drive is free, wipe [data]. What the fake node's GET storage shows when Do runs:
	// the drive free:           one POST to /os/1.0/system/storage/:wipe-drive, its body {"id": the id, "secure_wipe": false}. nil.
	// the drive in pool data:   no POST. nil, and Say got a line that contains "in pool data already, not wiped".
	// the drive in pool other:  the POST is sent, and the fake's 400 "drive is in use" is the step's error.
	// GET storage answers 500:  no POST, and the error is the step's.
}
func TestClientMarksWhatANodeAnswered(t *testing.T) {
	// incusos/client_test.go. The node answers a POST with 400 "nope": plan.IsFinal holds for the error.
	// No listener at the node's address: an error that plan.IsFinal fails for.
}
func TestCreateVolume(t *testing.T) // the POST's body has pool "data", name "incus" and use "incus", to /os/1.0/system/storage/:create-volume
func TestKeptDriveGetsANote(t *testing.T) {
	// Kept lists {node-1 data data} and the drive looks free: one note, which contains "node-1" and "--wipe node-1:data".
	// the drive in pool data: no note. Kept empty: no note.
}
func TestObserveKeeps(t *testing.T) // Observe with kept {"pools":[{"node":"node-1","drive":"data","pool":"data"}]}: State.Kept has it. With "{": an error that contains "kept".
func TestFallbackFromAnEarlierObservation(t *testing.T) {
	// a target that isn't Virtual, Earlier's node-1 has Fallback.Address ":9443", the node's Incus answers 503:
	// the observation reads node-1 by RouteFallback at <host>:9443. Without Earlier: unread.
}
```

- [ ] **Step 2: Run `go test ./incusos/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `go test ./incusos/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `incusos: Mark the errors a node answered`, `incusos: Add the nodes' storage and the drive rule`, then `incusos: Reach a real node's fallback listener where an earlier observation found it`.

---

### Task 9: the cluster module's settings, certificates and diagnosis

**Files:**
- Create: `cluster/settings.go`
- Modify: `cluster/state.go`, `cluster/module.go`
- Test: `cluster/settings_test.go`, `cluster/module_test.go`

**Interfaces:**
- Consumes: `topology.Section`, `incusos.PoolSpec`, `incusos.DriveID`.
- Produces, for Task 10:

```go
// Settings is the cluster module's section of a topology.
type Settings struct {
	Pools []PoolSettings `json:"pools" yaml:"pools"`
}

// PoolSettings is a pool every member has: an Incus pool on a local pool of the node's drives.
type PoolSettings struct {
	Name   string   `json:"name" yaml:"name"`
	Driver string   `json:"driver" yaml:"driver"`
	Drives []string `json:"drives" yaml:"drives"`
	Layout string   `json:"layout,omitempty" yaml:"layout,omitempty"`
}

// SettingsOf reads and checks the topology's cluster section. A topology without one has no pools.
func SettingsOf(t *topology.Topology) (Settings, error)

// PoolSpecs are the settings' pools as node has them.
func (s Settings) PoolSpecs(t *topology.Topology, virtual bool, node string) []incusos.PoolSpec

// Certificate is a certificate of the cluster's trust store.
type Certificate struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // "client", "server" or "metrics"
	Fingerprint string `json:"fingerprint"`
}

// State gains: Certificates []Certificate `json:"certificates"`
```

Decisions:
- `SettingsOf` refuses, naming the pool: an empty or repeated name, a driver other than `zfs`, no drives, a drive some node of the topology lacks, more than one drive without a `layout`, and a `layout` that isn't one of `zfs-raid0`, `zfs-raid1`, `zfs-raid10`, `zfs-raidz1`, `zfs-raidz2`, `zfs-raidz3`. One drive without a `layout` is `zfs-raid0`.
- `Reads()` becomes `["incusos"]`: the module's gates read that part, Task 10. A binary with `cluster` and without `incusos` then refuses to start, as SPEC 5.5 says.
- The certificates are read with `GET /1.0/certificates` in the read of the cluster's lists, only once the cluster is formed, sorted by name then fingerprint. The certificate itself isn't kept.
- **The diagnosis by member name.** `Diagnose` asks the node's own `GET /1.0` for `environment.server_name` and uses that name for its roles and as the target of its pool reads. When it differs from the name the node has in the model, which it does when a real cluster's nodes are known only by address, the first line is `is member <name>`.

- [ ] **Step 1: Write the failing tests.**

```go
// cluster/settings_test.go
func TestSettingsOf(t *testing.T) {
	// Reference():                                  one pool {data zfs [data]}, no error
	// a topology without the section:               no pools, no error
	// driver "btrfs":                               contains "data" and "btrfs"
	// drives [data, nope]:                          contains "nope"
	// two drives, no layout:                        contains "layout"
	// two drives, layout "zfs-raid1":               no error
	// layout "mirror":                              contains "mirror"
	// two pools named data:                         contains "data"
	// a field "size" in the section:                an error
}
func TestPoolSpecs(t *testing.T) {
	// Reference(), virtual, node-2: [{data zfs-raid0 [{data /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data}]}]
	// two drives with layout zfs-raid1: Type zfs-raid1
}

// cluster/module_test.go
func TestObserveCluster(t *testing.T) {
	// as before, and: the fake's /1.0/certificates gives a client "virga" and servers "node-1" to "node-3".
	// State.Certificates has the four, by name, with their type and fingerprint and no PEM in the part's JSON.
}
func TestDiagnoseNamesTheMember(t *testing.T) {
	// a model whose only node is keyed by a fake's address. The fake answers as server_name "node-2",
	// a voter among three members, with pool data Created at ?target=node-2:
	// Lines has "is member node-2", "its roles: database" and "pool data: Created". Answered is true.
}
func TestReads(t *testing.T) // Module{}.Reads() is ["incusos"]
```

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement.** `cli/cli_test.go`'s module lists that have `cluster` alone gain `incusos`.
- [ ] **Step 4: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `cluster: Read the topology's pools and the trust store, and name a member in its diagnosis`.

---

### Task 10: `virga cluster bootstrap` and `virga cluster join`

**Files:**
- Create: `cluster/bootstrap.go`, `cluster/join.go`, `test/hooked/hooked.go`
- Modify: `cluster/module.go`, `cluster/checks.go`, `internal/fake/node.go`
- Test: `cluster/bootstrap_test.go`, `cluster/join_test.go`, `cluster/hooks_test.go`

**Interfaces:**
- Consumes: `op.New`, `op.Spec`, `plan.Hooks`, `plan.Final`, `incusos.StorageGates`, `incusos.StorageSteps`, `incusos.From`, `SettingsOf`, `Settings.PoolSpecs`, `State.Certificates`.

```go
// cluster/bootstrap.go
type BootstrapArgs struct {
	Founder string   `flag:"founder" help:"The node that forms the cluster, the topology's first when not given"`
	Wipe    []string `flag:"wipe" help:"A drive to wipe before its pool is created, as <node>:<drive>. Never implied"`
}

var Bootstrap = op.New(op.Spec[BootstrapArgs]{Name: "bootstrap", /* ... */ Plan: planBootstrap})

// Bootstrapper is a module that takes part in bootstrap.
type Bootstrapper interface {
	// ClusterFormed adds what the module does once the founder is a cluster, before any join.
	ClusterFormed(p *plan.Plan, c *model.Cluster, a BootstrapArgs)
}

// cluster/join.go
type JoinArgs struct {
	Node string   `arg:"node" help:"The node to join, by its name in the topology"`
	Wipe []string `flag:"wipe" help:"A drive to wipe before its pool is created, as <node>:<drive>. Never implied"`
}

var Join = op.New(op.Spec[JoinArgs]{Name: "join", /* ... */ Plan: planJoin})

// Joiner is a module that takes part in a join, bootstrap's joins included.
type Joiner interface {
	BeforeJoin(p *plan.Plan, c *model.Cluster, a JoinArgs)
	AfterJoin(p *plan.Plan, c *model.Cluster, a JoinArgs)
}

// cluster/module.go
func (Module) Operations() []op.Definition // Bootstrap, Join

// cluster/checks.go
// PoolsCreatedOn holds when every pool of the cluster's part is Created on member.
func PoolsCreatedOn(member string) model.Check

// internal/fake/node.go
// Operation answers path with an operation that has ended in success with metadata, as Incus answers a change.
func (n *Node) Operation(path string, metadata map[string]any)
// FailedOperation answers path with an operation that has ended in failure with reason.
func (n *Node) FailedOperation(path string, reason string)
// Bodies are the bodies of the requests to path, in order.
func (n *Node) Bodies(path string) []string

// test/hooked/hooked.go
// Package hooked is a test-only module that takes part in every hook and records the order it is called in.
package hooked

type Module struct {
	Label string                                        // its name
	After []string                                      // its Reads
	Log   *Log
	OnDo  func(ctx context.Context, moment string) error // called by each of its steps. nil: nothing.
}

// Log is what the modules sharing it did, in order: "<label> gate <moment>", "<label> do <moment>".
type Log struct{ /* locked */ }

func (l *Log) Lines() []string
```

`hooked.Module` implements `module.Module` with an empty part and no checks, `Bootstrapper` and `Joiner`. At each moment, `formed`, `before <node>` and `after <node>`, it adds a gate `<label> <moment>` that logs and holds, a step `<label> <moment>` without a `Done` whose `Do` logs and calls `OnDo`, and a postcondition `<label> <moment>` that holds.

Decisions:

**Both operations**
- `TakesPart`: bootstrap's is a `Bootstrapper` or a `Joiner`, join's is a `Joiner`.
- The gate `topology` comes first and refuses a model without a topology: `<operation> needs the cluster's topology. A real cluster gets one from an adapter, which this Virga doesn't have yet`. It also refuses what `SettingsOf` refuses, a founder or a node the topology lacks, and a `--wipe` value that isn't `<node>:<drive>` with a node of the topology and a drive of one of the pools. When it fails the plan function adds nothing else.
- The member's name is always the node's name in the topology.
- A pool's member-specific value is `source`, `<pool>/incus`. A node's pools are `PoolSpecs` with `virtual` from the incusos part.
- `Do` reaches a node's own Incus with `a.Target.Incus(ctx, "https://"+address)`, addresses from the model the plan was built from.

**Bootstrap**, founder `F`, the others `N` in topology order:

| Gates, in order | Refuses when |
|---|---|
| `topology` | above |
| `node <n> can cluster`, per node | the node's IncusOS wasn't read or isn't ready, nothing answers at its address, or its Incus says it's clustered and it isn't a member in the model |
| `one release` | two nodes run different releases, both named |
| `drive <n>:<d>` | `incusos.StorageGates`, per node |

| Entries, in order | `Do` | `Done` |
|---|---|---|
| `incusos.StorageSteps` for `F` | | |
| step `form the cluster on <F>` | sets `cluster.https_address` to `F`'s address in the server's config, then `PUT /1.0/cluster` with `server_name` `F` and `enabled`, and waits for the operation | `F` is a member |
| step `create pool <pool>`, per pool | reads the pool. Absent, it defines it at `?target=<F>` with `source`, then creates it with the driver alone. Pending, it only creates it. | the pool is `Created` on `F` |
| each `Bootstrapper`'s `ClusterFormed` | | |
| the join's entries for each `N`, below, reaching the cluster at `F`'s address | | |

Postconditions: `every node is an online member`, `every pool is created on every member`.

**Join**, node `N`:

| Gates, in order | Refuses when |
|---|---|
| `topology` | above |
| `the cluster is formed` | the model has no `Server` |
| `node <N> can join` | below |
| `release of <N>` | `N`'s release isn't the one every member that was read runs |
| `drive <N>:<d>` | `incusos.StorageGates` |

`node <N> can join` is decided from what `N`'s own Incus says and from the member list:

| `N` says it's clustered | a member is named `N` | |
|---|---|---|
| no | no | passes |
| yes | yes | passes, it has joined already |
| no | yes | refuses: `member <N> is still in the cluster and node <N> isn't part of it. Remove the old member first, virga cluster remove <N>` |
| yes | no | refuses: `<N> already belongs to another cluster` |

It refuses too when `N` wasn't read, isn't ready or doesn't answer.

| Entries, in order | `Do` | `Done` |
|---|---|---|
| step `clear <N>'s certificate` | asks the cluster for its members and its certificates. When `N` is no member, deletes every certificate of type `server` named `N`, and says `deleted the server certificate <fingerprint> named <N>` for each. | `N` is a member, or no certificate of type `server` is named `N` |
| each `Joiner`'s `BeforeJoin` | | |
| `incusos.StorageSteps` for `N` | | |
| step `join <N>`, deadline 2 minutes | asks the cluster for a join token under the name `N`, reads the cluster's certificate from its `GET /1.0`, then `PUT /1.0/cluster` on `N` with `server_name` `N`, `enabled`, `server_address` `N`'s, `cluster_address` the member's it asked, `cluster_certificate`, `cluster_token` and a `member_config` entry of entity `storage-pool`, key `source`, per pool. Waits for the operation. | `N` is a member |
| wait `<N> is online with its pools`, 5 minutes | | `MemberIs(N, Online)` and `PoolsCreatedOn(N)` |
| each `Joiner`'s `AfterJoin` | | |

The join operation reaches the cluster at the members that are `Online` in the model, by name, the first that answers. Postconditions: `<N> is an online member`, `every pool is created on <N>`.

- The token is in no error, no line of the run and no log. An error of the join's `PUT` is passed on as Incus gave it.
- **Every `Do` of the module marks what Incus answered,** decision 2, with one helper, `answered(o incus.Operation, err error) error`. It returns `plan.Final(err)` when the error holds an `api.StatusError`, or when `o` isn't nil and its `Get().StatusCode` is final, which is an operation that ended in failure. Any other error it returns as it is: a request that got no answer, and a wait that lost its operation, which is what a join sees when the node's Incus restarts under it.
- `PoolsCreatedOn` fails for a member the part has no pools for, for a pool that wasn't read and for a status other than `Created`, each named. It holds when the cluster has no pools.

- [ ] **Step 1: Write the failing tests.** `nodes(n)` is a hand-built model of the reference topology cut to `n` nodes, every node installed as Task 8's fixture, not clustered, with both modules' parts. `formed(c, members...)` makes those nodes members, `Online`, with pool `data` created on each. Plans are built with `Bootstrap.With(...).Plan(plan.New(modules), c)`.

```go
// cluster/bootstrap_test.go
func TestBootstrapPlan(t *testing.T) {
	// nodes(3), BootstrapArgs{}. Gate names, in order:
	//   topology, node node-1 can cluster, node node-2 can cluster, node node-3 can cluster, one release,
	//   drive node-1:data, drive node-2:data, drive node-3:data
	// Entry names, in order:
	//   create pool data on node-1, create volume data/incus on node-1, form the cluster on node-1, create pool data,
	//   clear node-2's certificate, create pool data on node-2, create volume data/incus on node-2, join node-2, node-2 is online with its pools,
	//   and the same five for node-3.
	// Post names: every node is an online member, every pool is created on every member.
	// Every gate holds, no step is named "wipe ...", and Validate is nil.
}
func TestBootstrapFounder(t *testing.T) {
	// Founder node-2: "form the cluster on node-2", then the joins of node-1 and node-3 in that order.
	// Founder node-9: the gate topology fails and names node-9, and the plan has no entry.
}
func TestBootstrapGates(t *testing.T) {
	// node-2 unread:                         "node node-2 can cluster" fails, contains "doesn't answer"
	// node-2 not ready:                      fails, contains "isn't ready"
	// node-3 at another release:             "one release" fails, contains both releases
	// node-2 clustered, the model unformed:  "node node-2 can cluster" fails, contains "already"
	// node-1's data drive boots:             "drive node-1:data" fails
	// a model without a topology:            "topology" fails, contains "topology"
}
func TestBootstrapWipe(t *testing.T) {
	// Wipe [node-2:data]:  one wipe step, "wipe node-2:data", right before "create pool data on node-2"
	// Wipe [node-9:data], [node-2:nope], [node-2]: the gate topology fails and names the value
}
func TestBootstrapPassesItsGatesHalfway(t *testing.T) {
	// formed(nodes(3), "node-1"): every gate holds, "form the cluster on node-1" and "create pool data" are Done, "join node-2" isn't.
	// formed(nodes(3), all three): every gate holds, every step with a Done is Done, and every postcondition holds.
}
func TestFormTheCluster(t *testing.T) {
	// the step's Do on a fake node-1: PUT /1.0 carries config cluster.https_address = the fake's address,
	// PUT /1.0/cluster carries {"server_name":"node-1","enabled":true}.
}
func TestCreatePool(t *testing.T) {
	// absent: POST /1.0/storage-pools?target=node-1 with {"name":"data","driver":"zfs","config":{"source":"data/incus"}},
	//         then POST /1.0/storage-pools without target and without source.
	// Pending: the second POST alone.
}

// cluster/join_test.go
func TestJoinPlan(t *testing.T) {
	// formed(nodes(3), "node-1", "node-2"), JoinArgs{Node: "node-3"}. Gate names:
	//   topology, the cluster is formed, node node-3 can join, release of node-3, drive node-3:data
	// Entry names: clear node-3's certificate, create pool data on node-3, create volume data/incus on node-3, join node-3,
	//   node-3 is online with its pools. Posts: node-3 is an online member, every pool is created on node-3.
}
func TestJoinGates(t *testing.T) {
	// nodes(3), unformed:                              "the cluster is formed" fails
	// node-3 unclustered, an Offline member node-3:    "node node-3 can join" fails, contains "virga cluster remove node-3"
	// node-3 clustered and a member:                   holds
	// node-3 clustered and no member:                  fails, contains "another cluster"
	// node-3 at another release than the members:      "release of node-3" fails
	// Node node-9:                                     "topology" fails
}
func TestClearCertificate(t *testing.T) {
	// Done: holds with no certificate named node-3, holds with one when node-3 is a member, fails with one otherwise.
	// Do, node-3 not among the fake's members, certificates server node-3 (fp f3) and client node-3 (fp c3):
	//   exactly one DELETE, /1.0/certificates/f3, and Say got one line, which contains "f3" and "node-3".
	// Do, node-3 among the fake's members: no DELETE, and Say got nothing.
}
func TestJoin(t *testing.T) {
	// fakes for node-1, a member, and node-3. node-1's POST /1.0/cluster/members is an Operation whose metadata is a token's.
	// node-1 got {"server_name":"node-3"}. node-3's PUT /1.0/cluster has server_name node-3, enabled, server_address node-3's,
	// cluster_address node-1's, cluster_certificate node-1's, a cluster_token that isn't empty,
	// and member_config [{"entity":"storage-pool","name":"data","key":"source","value":"data/incus"}].
	// With node-3's PUT answering 500 "boom": the error contains "boom", plan.IsFinal holds for it,
	// and it doesn't contain the token's secret.
	// With node-3's PUT a FailedOperation "bad source": the error contains "bad source" and plan.IsFinal holds.
	// With node-3's wait for the operation closing the connection without an answer: an error that plan.IsFinal fails for.
}
func TestPoolsCreatedOn(t *testing.T) // holds on formed's member, fails naming the pool when it is Pending or unread, fails for a member without pools

// cluster/hooks_test.go, package cluster_test
func TestHooksRunInModuleOrder(t *testing.T) {
	// modules [incusos, cluster, hooked b (After [a]), hooked a], ordered by module.Order. Bootstrap's plan on nodes(2):
	// "a formed" comes before "b formed" among the entries, between "create pool data" and "clear node-2's certificate".
	// "a before node-2" and "b before node-2" come after "clear node-2's certificate" and before "create pool data on node-2".
	// "a after node-2" and "b after node-2" come after "node-2 is online with its pools".
	// The gates and the postconditions have a's before b's at each moment.
}
func TestTakesPart(t *testing.T) // Bootstrap and Join take hooked.Module, neither takes incusos.Module
```

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Add `Operation`, `FailedOperation` and `Bodies` to `internal/fake/node.go`.** An operation is answered as Incus answers one: status 202, type `async`, and a `GET /1.0/operations/<id>/wait` that reports success with the metadata, or for a failed one the status `Failure` with the reason as its `err`. The connection that closes without an answer is a `HandleFunc` of the test's own on the wait's path.
- [ ] **Step 4: Implement `cluster/join.go`, `cluster/bootstrap.go`, `PoolsCreatedOn` and `Operations`.** Everything but `TestHooksRunInModuleOrder` and `TestTakesPart` passes.
- [ ] **Step 5: Write `test/hooked/hooked.go`** and the two tests that use it.
- [ ] **Step 6: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0. `go run ./cmd/virga cluster --help` lists `bootstrap`, `join` and `healthy`, and `go run ./cmd/virga cluster join --help` names no module that takes part.
- [ ] **Step 7: Commit** `internal/fake: Answer with operations and keep request bodies`, `cluster: Add bootstrap and join`, `tests: Add a module that takes part in every hook`, then `cluster: Test the order of hooks among modules`.

---

### Task 11: the proof on three nodes, and recorded models

**Files:**
- Create: `test/system/bootstrap_test.go`
- Create: `test/models/three-installed.json`, `test/models/founded.json`, `test/models/clustered.json`
- Test: `incusos/recorded_test.go`, `cluster/recorded_test.go`

**Interfaces:**
- Consumes: everything above, through `cli.Run`, `hooked.Module`, `env.Open`, `runtime.OpenRecords`.

`TestBootstrap` runs `cli.Run` in the test's process with the reference topology under the test's name and the modules `incusos`, `cluster`, `hooked b` (After `a`) and `hooked a`, in that order, sharing one `hooked.Log`. Its steps share one environment and each works on what the one before left.

Decisions:
- **`installed` by hand.** Layers come with phase 4. After `create`, the test stops every machine, snapshots each under the name `installed` with `Machine.Snapshot`, starts them and waits with `install.Ready`. `restore` stops them, restores that snapshot, removes what `incusos` kept with the environment's keeper, abandons the environment's unfinished operation if it has one, starts them and waits again.
- **The kill** is the context of that one `cli.Run`, cancelled by `a`'s `OnDo` at the moment `formed`, the first time it is called. The step returns the context's error. A process that died differs from this only in the record's `Host` and `PID`, which Task 5's tests cover.
- **The failed join** is made behind the engine's back: a join token from the founder through a plain Incus client, then `PUT /1.0/cluster` on `node-3` with a `source` of `nope/incus`. Incus trusts the joining server before it creates its pools, so this fails after the point the spec asks about.
- **What `settles` settles is known from the source of Incus v7.8.0,** and the step confirms it on the release the test installs. `clusterPutJoin` in `cmd/incusd/api_cluster.go` calls `cluster.SetupTrust` before `clusterInitMember` creates the pools, and nothing reverts it, so a join that fails on its pools leaves the node's server certificate trusted. `SetupTrust` in `internal/server/cluster/connect.go` ignores a 409 from `CreateCertificate`, so a retry from the same node with the same certificate isn't blocked by it. The step logs both sides and fails only when the resume does. Task 12 reports a log that differs from the source.
- **The release** is the one `VIRGA_RELEASE` names: `create` passes `--release` from `testRelease()` as `TestCLI`'s does, and fails when the environment is at another.

- [ ] **Step 1: Write the system test.**

```go
func TestBootstrap(t *testing.T) // the steps below, each a t.Run that stops the test when it fails

// create:    env create with three nodes: exit 0, "install: node-N: step 8, installed" for each of the three,
//            and every node's step 2 line comes before any node's step 8 line. Then the installed snapshots.
// record:    model record three-installed.json.
// dryrun:    cluster bootstrap --dry-run: exit 0, "step form the cluster on node-1: to do", no record,
//            the project's keys as before, and cluster healthy exits 1 with "no cluster is formed".
// killed:    cluster bootstrap with the kill armed: exit 1, stderr names virga operation resume <id>.
//            operation list has it unfinished. The hooked log has every "gate" line before its first "do" line.
//            cluster bootstrap again: exit 2, naming resume and abandon. The environment is unlocked.
//            model record founded.json.
// resume:    operation resume <id>: exit 0. "step form the cluster on node-1: done already", "step join node-2: done",
//            "step join node-3: done", "post every node is an online member: ok". The record is done, with two runs.
// formed:    cluster healthy: exit 0. incusos ready: exit 0. status: three members Online, CLUSTERED yes.
//            Through a plain client on node-1: storage pool data is Created with source data/incus on each member,
//            and the members are named node-1, node-2 and node-3.
//            The project's user.virga.kept.incusos lists data on each of the three nodes.
//            model record clustered.json.
// again:     cluster bootstrap: exit 0, every step line is "done already" but the hooked ones, and nothing changed.
// hooks:     in the hooked log of the whole run "a do formed" comes before "b do formed",
//            and "a do before node-2" before "b do before node-2".
// founder:   restore, then cluster bootstrap --founder node-2: exit 0. cluster healthy: exit 0.
//            The same three member names and pool data Created on each.
// settles:   restore, then cluster bootstrap with the kill armed. The failed join of node-3 behind the engine's back:
//            it must fail. Log whether the founder's trust store now has a server certificate named node-3,
//            t.Logf("SETTLED: a failed join leaves the certificate trusted: %v", found).
//            operation resume <id>: exit 0, and cluster healthy: exit 0.
//            Log whether the resume's clear step deleted it, which is whether its output has
//            "deleted the server certificate" with node-3's name,
//            t.Logf("SETTLED: the resume's clear step deleted a certificate: %v", deleted).
//            Log the Incus version the founder's GET /1.0 gives, t.Logf("SETTLED: on Incus %s", version).
// delete:    env delete: exit 0, nothing of the environment is left.
```

- [ ] **Step 2: Run `just system -run TestBootstrap`.** Expected: PASS in about twenty minutes. Read a failure against these before changing code:
  - `form the cluster` is refused by Incus: `cluster.https_address` may need `core.https_address` to be the node's address and not a wildcard. Read the node's `GET /1.0` config and report what it holds.
  - `create pool data` fails on `source`: check the volume with `GET /os/1.0/system/storage` on the node, the dataset is `data/incus`.
  - `join` loses its connection and the node is a member a moment later: that is decision 2 working, the step should have passed. Look at the step's deadline.
  - `join` fails at once with an error of Incus and the node is a member a moment later: the error was marked final though the join went on. Report the error's text and which rule of `answered` marked it, don't widen the step.
  - A node hangs at its first boot during `create`: the test ran without `VIRGA_RELEASE`, see "Before the first system test".
  - A machine doesn't come back ready after `restore`: stop and report it with the diagnosis. Phase 4's layers rest on the same restore. Until it is understood, `founder` and `settles` may each create an environment of their own.
  - `settles`: the failed join leaves `node-3` unable to join again. Report what its Incus answers. The step is last so that nothing else rests on it.
  - `settles` logs `false` for the certificate: the release's Incus differs from v7.8.0 here. Report its version and leave the step as it is.
  - The three nodes need about 12 GiB. A node that stops during the install with the host short of memory isn't a bug in this phase.

- [ ] **Step 3: Run `just system`,** every system test. Expected: PASS.

- [ ] **Step 4: Record the models.** `VIRGA_RECORD=$PWD/test/models just system -run TestBootstrap`. Read the three new files and confirm none holds a key, a token or a recovery key.

- [ ] **Step 5: Write the tests against the recordings.** Both load with the codec of `incusos.Module{}` and `cluster.Module{}`.

```go
// cluster/recorded_test.go
func TestDecideOnRecordedModels(t *testing.T) {
	// three-installed.json, Bootstrap with no arguments: every gate holds, no step with a Done is Done, Validate is nil.
	//   Join node-3: "the cluster is formed" fails.
	// founded.json, Bootstrap: every gate holds. "form the cluster on node-1" and "create pool data" are Done, "join node-2" isn't.
	//   Join node-2: every gate holds.
	// clustered.json, Bootstrap: every gate holds, every step with a Done is Done, every postcondition holds.
	//   Join node-3: "node node-3 can join" holds, and every step with a Done is Done.
	//   Bootstrap --founder node-2: every gate holds, every step with a Done is Done.
	// clustered.json with node-3's own answer set to not clustered: Join node-3's "node node-3 can join" fails with "virga cluster remove node-3".
}

// incusos/recorded_test.go
func TestDriveRuleOnRecordedModels(t *testing.T) {
	// three-installed.json: the gate "drive node-1:data" holds, and so does the gate for node-2 and node-3.
	//   A pool on the root drive's id: the gate fails with "boots the node".
	//   A pool named "other" on the drive of pool "local": the gate fails with "belongs to pool local".
	// clustered.json: the gates hold, both storage steps of every node are Done, State.Kept lists three pools,
	//   and with node-2's drive set to free the plan has a note that names node-2.
}
```

- [ ] **Step 6: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 7: Commit** `tests: Add the system test for bootstrap`, `tests: Record models of three nodes before, during and after bootstrap`, `cluster: Test the plans against recorded models`, then `incusos: Test the drive rule against recorded models`.

---

### Task 12: the record of the phase

**Files:**
- Modify: `docs/SPEC.md` (sections 5.5, 5.6, 6.1, 6.2, 6.3, 7.4, 9, 10.2, 11, 14)

- [ ] **Step 1: Record the decisions** in `docs/SPEC.md`, each where its subject is:
  - 5.5 "The core": `Server` holds the address that answered and the certificate's fingerprint. "What a module keeps": the observer is handed the document, and an environment's and a real cluster's are behind one keeper.
  - 5.6 "The plan": postconditions share one deadline of 5 minutes. "Steps": `Done` is a check on a fresh observation. An error the cluster answered fails the step at once, marked with `plan.Final` as is any failure that waiting can't change, and `Done` decides until the deadline only when the answer was lost. "Waits": a remedy that changed nothing prints the diagnosis. "The operation record": the three files, a record exists from the first entry on, the process that runs it, when a resume is refused, and that a dry run is allowed beside an unfinished operation. A gate passes on what its own operation already did.
  - 6.1: `TakesPart`, the tags `arg`, `flag` and `help`, the types an argument can have, and `op.Owner`.
  - 6.2: the storage part, with the three steps and what the module keeps. The wipe reads the node's storage first and leaves a drive that is already in the pool being created. A real node's fallback listener is a route from a run's second observation on.
  - 6.3: the join's token and its join are one step, and the certificate step is always planned. The four cases of "the node can join". A pool's `layout`. Bootstrap's step 6 and its `--cluster <name>` come with real topologies. The certificates in the module's part.
  - 7.4: when the listing of a plan is printed, and the header's two forms.
  - 9: a confirmation is the word `yes`. `virga operation wait` comes with `--detach`. A check's command prints one line and exits 1 with nothing on stderr.
- [ ] **Step 2: Write what was settled.** Section 14's phase 3 "Settles" becomes the answer, in three facts, and 6.3's certificate step says the third:
  - A join that fails on its pools leaves the node's server certificate trusted. At Incus v7.8.0 `clusterPutJoin` calls `cluster.SetupTrust` before `clusterInitMember` creates the pools, and nothing reverts it.
  - A retry from the same node with the same certificate goes through anyway, because `SetupTrust` ignores a 409 from `CreateCertificate`.
  - The step that clears the certificate is for a node that comes back with a new certificate under the old name.

  With them goes what Task 11's `settles` logged: whether the certificate was found, whether the resume's clear step deleted it, and the Incus version of the release it ran on. A log that differs from the source is reported to the user and written as it was seen, with both versions named. If a failed join left the node unable to join again, that goes to section 12 as a limitation, with what gets past it.
- [ ] **Step 3: Update the status.** Section 10.2 gets a sentence on what `TestBootstrap` costs, from Task 11's run. Section 11's first line names phase 3, and its `bootstrap, join` row gets the date under "Decide tests" and "yes" with the date and the release under "Virtual cluster", the release `VIRGA_RELEASE` named for the run. "Real hardware" stays empty. That 202612182214 hangs at boot on the workstation stays out of the spec.
- [ ] **Step 4: Run `just check`.** Expected: exit 0.
- [ ] **Step 5: Commit** `docs: Record what phase 3 settled`.

---

## Proof

Phase 3 is done when `just check`, `just test` and `just system` pass on the workstation and section 14's six proofs map to these:

| Proof in SPEC 14 | Where |
|---|---|
| three nodes install in parallel and bootstrap forms the reference cluster with its `data` pool | `TestBootstrap`, "create", "resume" and "formed" |
| `--dry-run` changes nothing, and a second run finds every step done | `TestBootstrap`, "dryrun" and "again", and `TestDryRun` |
| a bootstrap killed halfway resumes from its record | `TestBootstrap`, "killed" and "resume", and Task 5's resume tests |
| `--founder node-2` forms the same cluster | `TestBootstrap`, "founder" |
| decide tests against recorded models, the drive rule's gates among them | `TestDecideOnRecordedModels` and `TestDriveRuleOnRecordedModels` |
| a test-only module that implements every hook shows that all gates run before any step and that the order among modules holds | `TestBootstrap`, "killed" and "hooks", `TestHooksRunInModuleOrder` and `TestGatesAllRunBeforeAnyStep` |

Settled: whether a failed join leaves the node's certificate trusted. It does at Incus v7.8.0 by its source, and a retry from the same node goes through anyway. `TestBootstrap`, "settles", confirms both on the release it installs, and Task 12 writes them into section 14.
