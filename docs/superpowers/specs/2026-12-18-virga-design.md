# Virga design

This is a first design of Virga, it is not a guide, it was written as the first draft and should only be used for historical reference. Where a current design differs from this document, the current design should be treated as the correct one.

Rain that evaporates before reaching the ground. Your changes fall on a cluster before reaching production or real hardware.

One tool that runs the routine operations on an Incus and IncusOS cluster and tests them on a virtual copy. Its engine knows Incus, IncusOS and clusters. Operations are Go modules: Virga ships the basics (bootstrap, join, removing a lost node, OS updates, LINSTOR, OVN), you write the rest for your use cases the same way, and anyone can reuse either. A thin adapter in your repository lists the modules and says what's specific to you. Your infrastructure code stays the code production runs, and gets everything environment-specific through one explicit seam.

Nothing assumes a task runner. In a test, an operation is an intent with checked outcomes, carried out by a module, an external command or you by hand.

The virtual cluster is built in layers, each cached as a snapshot whose key is a hash of the key below it and this layer's inputs:

| Layer | What it holds | Built by | Snapshot |
|---|---|---|---|
| Apps | one module group per test, fakes for the outside world | your infrastructure code | built per test |
| Platform | LINSTOR, OVN, storage pools, your infrastructure code | modules and your code | `platform` |
| Cluster | formed, joined, services enabled, remotes trusted | Virga's modules, or yours | `clustered` |
| IncusOS | installed from seeds, OS API ready, release pinned | the engine | `installed` |
| Machines | VMs, disks, TPM, firmware, the test LAN | the engine | `empty` |

The cluster and platform layers are built by Virga's modules unless you bind others. Change an app module and only that layer rebuilds. Bump IncusOS and everything from `installed` up rebuilds. A test starts from the lowest layer it needs.

## It finds the bugs manual steps hide, not the ones hardware hides

### Orchestration and configuration

The bugs users find when they run the steps by hand: a config that expects a particular member to found the cluster, storage pools with no bootstrap step, a LINSTOR controller newer than its satellites, an address read from the wrong NIC, a new OVN central that makes its own databases instead of joining. Then the member name a join uses, the certificate a failed join leaves trusted, a lost node's chassis, a rebuilt node's old pool on its drive. Manual runs find these one at a time and rarely get repeated. Rerunning the real config from a snapshot is cheap enough that it actually gets done.

### Out of reach

Hardware: GPU firmware, a UPS that stops answering on USB, NVMe firmware quirks. Virga tests what you configure and how you operate it, not what the machine does.

### Where it sits

kind does this for Kubernetes and Molecule for Ansible roles. Incus and IncusOS have test suites for themselves, none for a user's own cluster config. And Incus users already have the daemon Virga runs on.

## Operations observe, decide, then act, on the real cluster and the virtual one alike

Every operation, Virga's or yours, reads the live cluster into a typed model, works out a plan from it, and only then changes anything. The same code runs against production when a real cluster is named, and against the virtual cluster from the CLI or a test.

1. **Observe:** the Incus API, the IncusOS API, LINSTOR's REST API and the OVN centrals.
2. **Model:** typed cluster state.
3. **Decide:** a plan and its safety gates, pure Go, unit-tested.
4. **Act:** idempotent steps, through the same APIs. On a real cluster with `--cluster`, on the virtual one by default.

The engine finds what it needs from Incus itself. The LINSTOR controller's address is in `storage.linstor.controller_connection`, the OVN centrals are the instances that own the addresses in the northbound connection, and member roles and OS versions come from the Incus and IncusOS APIs.

In a test, a scenario asks for an outcome, an intent such as `RemoveNode(node-1)`, and the binding decides who carries it out:

- **a module**, Virga's or yours: observe, decide, act
- **an external command**: any tool, it answers with an exit code
- **by hand**: the test pauses and opens a shell

Either way the same postconditions are checked, for this one: the member is gone, raft and chassis are clean, LINSTOR forgot it, the data is intact. The checks decide whether it worked, whoever did it.

### Virga's modules

- **Install media:** images built from seeds, the same ones for a VM and for a USB stick.
- **Bootstrap:** trust, form the cluster, join with each member's config, enable the IncusOS services (LINSTOR satellite, OVN chassis), create the storage pools without ever wiping a drive that belongs to a pool or boots the node.
- **Join:** a new or rebuilt node, after checking its Incus and LINSTOR versions and clearing a certificate a failed join left behind.
- **Remove a lost node:** refused while it answers, then the cluster, the OVN raft and chassis, LINSTOR.
- **OS updates:** stage, order, evacuate, reboot, wait until synced, with LINSTOR's exact-version rule.
- **Status, power off and on:** one model, the same readiness checks the tests use.
- **LINSTOR and OVN:** their parts of join, remove and update, and checks like replicas in sync, DRBD size drift and volumes only one side knows.

### Your modules, or external commands

- **Backups and restores:** too specific to each setup. The harness gives them fake repositories and checks the outcome.
- **Where the LINSTOR controller lives and how it's upgraded:** the linstor module finds it and decides the version, your module installs the package.
- **Your infrastructure code's state:** your module's part of remove and join, dropping a removed member's tofu entries for one.
- **What runs on the cluster isn't an operation at all:** apps and their config stay in your infrastructure code, fed through the seam.

### Decide is where the knowledge lives

A plan is a pure function of the model: which raft server was the lost node's, which member reboots first, whether rebooting one now keeps DRBD quorum, the OVN majority and enough database voters. It's unit-tested against models recorded from real and virtual clusters, in milliseconds, with no cluster running.

## Operations are Go modules, Virga's own included

A module is a Go package: what it observes, what it checks, the operations it offers and its part in other modules' operations. Virga compiles the modules your repository lists into one binary, the way Mage compiles magefiles.

`your-config/virga/` holds `main.go` with the module list, your own modules (`backup/`, `state/`), the topology, the seam and the `*_test.go` scenarios, and a `go.sum` that pins every module. Virga builds it once, cached by a hash of the sources, into one binary: the runtime (plans, confirmation, resuming, deadlines), Virga's modules (incusos, cluster, linstor, ovn) and yours (backup, state).

`virga cluster remove node-1`, put together from what's loaded:

| Module | Gate, all checked before any step | Steps, in this order |
|---|---|---|
| cluster | offline, and nothing answers at :8443 | remove the member, update the remote |
| ovn | the other centrals keep a majority | kick its central from both rafts, delete its chassis |
| linstor | its satellite isn't ONLINE | mark it lost |
| state, yours | none | drop its tofu entries, list what still names it |

A cluster on plain ZFS loads incusos and cluster only, and its remove is the first row.

Reuse comes from composition: the cluster module's remove knows nothing of LINSTOR or OVN, those modules add their own gates and steps when they're loaded. Every gate runs before anything changes. A script that checks LINSTOR only after the member is gone has to rely on being run again.

### What every module gets for free

The plan printed before anything changes, a dry run, confirmation and `--yes`. Resuming after a failure, because each step says how to tell it's already done. Deadlines with a diagnosis. The real cluster or the virtual one. And bindings in tests, so a scenario can hand any of its operations to a command or to you.

### The libraries are there

The Incus Go client. golinstor, which Incus itself uses for its LINSTOR driver. incus-osd's `api` package with the seed and service types, which Incus imports too. One gap: Incus's OVN client lives under `internal/`, which Go won't let another module import. The ovn module runs `ovn-appctl` in the central instances through the Incus exec API, and can bring its own libovsdb bindings later.

### External commands

For a tool that isn't Go, or a script you keep for now. It gets the target in its environment (the virtual cluster's client config in a test), the operation's arguments as JSON on stdin, and answers with its exit code: 0 done, 2 refused with nothing changed, anything else failed. JSON lines on stdout are optional progress. That's enough because Virga checks the postconditions afterwards, whoever did the work.

### The hard part is the API

Once someone else writes a module, the model's types and the operation interface can't change freely. Keep Virga's modules in Virga's repository and the API at v0 until three topologies run on it. The compiler checks every module against the API at build time, the main reason to compile them in. A module runs with the cluster's admin certificate, the same trust as a tofu provider, and `go.sum` pins exactly what runs.

A module's part in another's operation, names illustrative:

```go
// in Virga's linstor module
func (Module) RemoveMember(p *plan.Plan, c *model.Cluster, member string) {
	s, ok := c.LINSTOR.Satellites[member]
	if !ok {
		return // never in LINSTOR, or already lost
	}
	p.Gate("LINSTOR can't reach "+member, func() error {
		if s.Online {
			return errors.New("its satellite is ONLINE, LINSTOR only loses a node it can't reach")
		}
		return nil
	})
	p.Step(plan.Step{
		Say:  "LINSTOR loses " + member,
		Done: func(c *model.Cluster) bool { _, ok := c.LINSTOR.Satellites[member]; return !ok },
		Do:   func(ctx context.Context, e plan.Env) error { return e.LINSTOR.NodeLost(ctx, member) },
	})
}
```

### Where a config's own tooling goes

Configs grow their own tooling around the HCL, as task-runner recipes or scripts. Virga runs operations on clusters, it isn't a task runner. Chores that work on the repository rather than the cluster stay outside: a module interface built to observe, decide and act on a cluster is no fit for linting the HCL or wrapping a tofu plan, and stretching it would make Virga the task runner it's meant not to assume.

| A config's tooling | Becomes |
|---|---|
| building and flashing install media, creating the nodes' storage, staging and applying OS updates, rebooting a member, OS changelogs | Virga's incusos module, storage from the node descriptions the topology reads |
| forming the cluster, joining and removing members, the client's remote, powering the cluster off and on, pruning unused images | Virga's cluster module |
| creating LINSTOR's pools and controller, replica sync, DRBD size drift, volumes only one side knows, controller upgrades | Virga's linstor module, with your module installing the controller's package where it runs |
| OVN's part of joining and removing members | Virga's ovn module |
| a status overview of OS versions and replica health | `virga status`, each loaded module adds its part |
| restoring backups and the LINSTOR controller's database, cleaning the tofu state after a remove | your backup and state modules, on top of linstor's controller restore |
| a home-grown test harness | Virga itself, and Go tests |
| plan and apply, lint, encrypting secrets, scaffolding a new service or user, DNS and VPS deploys, instance logs | not cluster operations: they can be just recipes, or whatever you like, outside Virga |

## The engine owns the cluster. Your repository owns what runs on it.

The engine never names a tofu module, a script or a node of yours. The adapter is a Go module in a `virga/` directory next to your HCL, and the only code that knows your repository exists: which Virga modules to load, your own modules, your nodes, where your environment files are, and the scenarios. The same directory builds the binary you run against production and holds the tests.

**The engine**, a repository of its own, with Incus, IncusOS and cluster knowledge only:

| Part | What it does |
|---|---|
| substrate | VMs, disks, snapshots |
| modules | incusos, cluster, linstor, ovn |
| model | typed state, checks |
| runtime | plans, steps, the CLI |
| faults | kill, partition, slow disks |
| workspace | the staged repository, tofu |
| cache | layer keys, the snapshot store |
| fakes, probe | the outside world, a test workload |

**Your adapter**, `virga/` in your repository, the only code that knows your setup:

| Part | What it holds |
|---|---|
| modules | the list, and your own |
| topology | your nodes and drives, read from your node list |
| seam | VM facts to environment files |
| scenarios | `*_test.go`, bindings |

**Your repository:** structure (modules, root wiring), placement (which member runs what) and environment, which never enters the test. Your tools, scripts or recipes, are optional.

Knowledge flows one way: the adapter imports the engine, and only the engine's workspace touches your files, by copying structure and placement. It runs your tools only where a binding says so. Your environment (real drives, MACs, addresses, secrets, the state backend) is never copied: the seam writes the test's own from what the VMs actually have. Your tools are optional: Virga's modules cover the basics, and anything else can be a module of yours.

## The seam: your infrastructure code isn't instrumented, it's fed

Every input to tofu is one of three kinds, and each kind has exactly one way into the test:

| Kind | What it is | Into the test |
|---|---|---|
| structure | modules, root wiring | copied as is into the staged copy |
| placement | which member runs what | edited as data in the staged copy |
| environment | from the VMs' facts | written each run, with an override file. Your real environment files are never copied. |

tofu then runs on the staged copy.

The obvious way copies the checkout and links rendered files over parts of it. The copy itself is right, it's what lets a test run the working tree as it is with no secrets in reach. The fragile parts are an implicit list of overlaid files, overlays rendered once, and sed edits that stop matching when a line changes.

### Structure

Modules and the root's wiring. Identical in the test and in production, and a test never edits it. It's where users find most of the bugs when they run the steps by hand (a member's storage volumes, the LINSTOR controller's address), so it must be the real root, not a test-only one.

### Placement

Which member runs what: every target, where the LINSTOR controller and OVN centrals run, which member holds a passed-through device. Operations change it, so a scenario changes it the way an operator does, as data. In a typical config it's spread over literals in the root module.

### Environment

Drives, MACs, addresses, CIDRs, the IncusOS seeds that carry them, outside endpoints, secrets, the state backend and its key. The engine writes the test's own every run, seeds from IncusOS's own Go types so a bad one fails before an install. An override file (`*_override.tf`, tofu's own mechanism) swaps the backend and providers without touching your files.

### So does the infrastructure code need instrumenting?

Yes, but by contract rather than code. It has to read everything environment-specific from inputs, which a well-kept config mostly does already. What's left is placement and the outside endpoints. There should be no `var.is_test` switches: a config that branches on being tested isn't the one being tested. And tofu is only the first workspace: the engine can feed any tool that takes files and runs commands the same way.

| Option | Change to your code | How it breaks |
|---|---|---|
| Copy, overlay, sed | none | A forgotten file comes from production, an overlay goes stale, a sed line stops matching. |
| Copy with a seam manifest, structural edits (start here) | none | The adapter lists the environment files, and placement edits go through Go's hclwrite, which fails when the attribute it's told to set isn't there. |
| Placement as data (end state) | every node name in the root moves into a placement file: each target, where the LINSTOR controller and OVN centrals run, which member holds a passed-through device | Least. Operators, operations and tests edit the same file, and a plan shows the move. |
| Test roots that call your modules | none | Quietly. It skips the root's wiring, exactly where most of the bugs are. |

## Bite-sized: every test starts from the lowest layer it needs

### Plans without a cluster

The cheapest tests run no VMs at all: an operation's decide step against a recorded model. "Which raft server do I kick when the central already moved?" is a table test that runs in milliseconds.

### Layers as the unit

An install test starts from `empty`, a join or node-loss test from `platform`. Each layer's snapshot is keyed by the layer below and its own inputs, so a test never runs on a stale cluster and nothing unchanged gets rebuilt.

### Apps one group at a time

From `platform`, apply only the module under test from the real root (`-target=module.<app>`), with fakes for whatever it reaches outside. If `-target` pulls in too much, split the root into stacks, platform and app groups, so tofu scopes the plan itself.

### Checks as reusable invariants

A check is a Go function of the model that returns an error: `cluster.Healthy`, `linstor.Replicas(vol, 3)`, `ovn.RaftComplete`, `probe.MarkerIntact`. The same function serves `Eventually` while things settle, an assertion after each step, an operation's postcondition, and the CLI's status on the real cluster.

### Every wait explains itself

Every wait has a deadline. On timeout it prints what each member sees on its own: membership, database role, pool state, journal tail. A member stuck at boot shows up as "node-1 answers but can't reach the database leader" in the first minute, not as "the cluster doesn't answer" forever.

## Tests are plain Go, operations are intents

One scenario is one test, its steps are `t.Run` subtests, and a failed step leaves the cluster as it was for a look. A run's tests go one at a time against its virtual cluster, behind a build tag so a plain `go test ./...` stays fast. A binding with `ByHand` turns the same scenario into a guided rehearsal for someone who does the steps themselves. It's for rehearsing a runbook, not the default: cheap automated reruns are what find the bugs.

A sketch, names illustrative:

```go
// virga/main.go: the binary you run against production
func main() {
	virga.Run(
		incusos.Module, cluster.Module, linstor.Module, ovn.Module, // Virga's
		backup.Module, state.Module,                                // yours
	)
}

// virga/lose_node_test.go: who carries out what, the modules unless you say otherwise
var bind = harness.Bindings{
	backup.RestoreLINSTOR: harness.ByHand,                         // pauses, opens a shell, waits
	incusos.Update:        harness.Command("./scripts/update.sh"), // an external command
}

func TestLoseControllerNode(t *testing.T) {
	c := harness.Start(t, layers.Platform, bind) // restored from cache, or built
	p := c.Probe(t, "node-2")                    // container with a marker on a linstor volume
	c.Eventually(t, linstor.Replicas(p.Volume, 3))

	c.Kill(t, "node-1")                          // fault: the engine breaks it
	c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))
	c.Do(t, cluster.RemoveNode("node-1"))        // with ovn's, linstor's and state's parts

	c.Placement(t, func(p *Placement) {
		p.Move("linstor-controller", "node-2")
		p.MoveCentral("node-1", "node-4")
	})
	c.Apply(t)
	c.Do(t, backup.RestoreLINSTOR("latest"))     // yours, by hand in this binding

	c.Eventually(t, cluster.Healthy)
	p.Check(t, probe.MarkerIntact, probe.Reaches(c.Gateway()))
	c.Snapshot(t, "node-1-lost")                 // a named layer later tests start from
}
```

## Agent-friendly: one CLI for people and agents

People and agents use the same CLI. It follows the Incus CLI's conventions, and every command explains itself, so an agent learns Virga by reading its help as it goes.

The code and tests in a `virga/` directory can be written and run by a person, an agent, or both. Either gets the same two interfaces: the CLI to run operations and tests, and the Go API to write modules and scenarios.

### Why a CLI

- **Agents that can run Virga have a shell.** Virga needs a local Incus daemon and KVM, and tests run with `go test`.
- **Help is read on demand.** An agent reads `virga --help`, then `virga cluster --help`, only as far as its task needs.
- **Long operations fit.** A cluster from nothing takes a quarter of an hour or more. An operation can run in the background while the agent waits in pieces that fit its tool time limit.
- **Same commands for people and agents.** Anything an agent ran, a person reruns by copying the command.
- **The help describes this repository.** The binary is built with the repository's modules, so `virga --help` lists exactly the operations this setup has.

### Incus's conventions

- **Noun, then verb,** each module a noun: `virga cluster remove node-1`, `virga incusos update`, `virga linstor synced`.
- **Incus's verbs:** list, show, info, create, delete, start, stop, restart, and `snapshot create`, `restore`, `list`.
- **`--format csv|json|table|yaml|compact`** on every list and show, `-c` for columns where it lists, and `--project` where it applies.
- **Help on every command:** a one-line summary, a description and an Examples section, as each Incus command has through cobra's `cmd.Example`. Built on cobra too, so help, usage errors and shell completion behave the same.

### Where Virga differs, so an agent can run it too

- **It never waits on a stdin that isn't a terminal.** Where a question would come, it refuses and names the flag that answers it, `--yes` or a value. The Incus CLI reads YAML from a stdin that isn't a terminal and asks for certificate fingerprints, either one hangs an agent.
- **Exit codes mean something:** 0 done, 2 refused with nothing changed, 1 failed, the same contract as external commands.
- **`--dry-run` on every operation** prints the plan and changes nothing.
- **Long operations detach.** `--detach` returns an operation id, `virga operation wait <id> --timeout 5m` returns when it's done or the timeout passes, and `virga operation show` and `log` tell the rest.
- **Output is quiet.** One line per step, each command's full output in the run's log, and on a failure the diagnosis and the log's path. `--format json` prints the same events as JSON lines.
- **Errors name the next step,** the command or the flag that gets past them.
- **It never uses the Incus client's default remote.** Operations run on the virtual cluster unless a real one is named with `--cluster <remote>`, and changes there need `--yes`. A default remote that points at production turns an agent's slip into a change on production.

What an agent sees exploring a repository's build, names illustrative. `backup` is the repository's own module, listed with Virga's.

```
$ virga --help
Description:
  Run and test operations on Incus and IncusOS clusters

Usage:
  virga [command]

Available Commands:
  backup      Restore volumes and the LINSTOR controller
  cluster     Form, join, remove and power cluster members
  env         Virtual clusters: create, start, stop, snapshot
  incusos     Install media, OS updates and reboots
  linstor     LINSTOR pools, controller and replica checks
  operation   Operations running in the background
  ovn         OVN centrals and chassis
  status      The cluster's state, from every loaded module
  test        Run the scenarios in virga/

Global Flags:
  --cluster   A real cluster, by Incus remote name
  --format    csv|json|table|yaml|compact
```

```
$ virga cluster remove --help
Description:
  Remove a member that's lost for good. Refuses one
  that still answers. Loaded modules add their own
  checks and steps, linstor and ovn among them.

Usage:
  virga cluster remove <member> [flags]

Examples:
  virga cluster remove node-1 --dry-run
  virga cluster remove node-1 --cluster home --yes

Flags:
  --detach    Return an operation id, don't wait
  --dry-run   Print the plan, change nothing
  --yes       Change a real cluster without asking

Exit codes:
  0 done, 1 failed, 2 refused with nothing changed
```

### The Go API, for writing modules and tests

**Doc comments with runnable examples.** Every exported type and function of the harness and module packages has a doc comment, and the main ones have `Example` functions, which `go doc` prints and `go test` runs, so the examples can't go stale.

**`virga init` and `virga test`.** `init` creates a `virga/` directory with `main.go`, `go.mod` and one passing scenario, a working start to copy from. `test` runs `go test` there with the run log and the failure diagnosis of every other command.

## Tool shape: a library, one binary on top

The binary has two faces over one library: operations on a cluster, from whichever modules it was built with (`virga status`, `virga cluster remove node-1`, `virga linstor synced`), and the virtual clusters themselves (`virga env create`, `start`, `stop`, `snapshot create`, `restore`, `shell`). Every operation shows its plan before it changes anything.

| Shape | Good at | Costs |
|---|---|---|
| Go library, one CLI, `go test` (picked) | One language. A debugger and stack traces. The CLI and the tests share every operation and check. | A virtual cluster belongs to the process that runs it, one per Incus project. |
| Daemon with an API, like kind or minikube | Environments outlive runs. Several clients, CI runners among them. | A service to run, version and secure. Overkill for one developer, and it can come later on top of the library. |
| Machines in tofu, Go orchestrating | Familiar and declarative for the VMs. | Two state models. Faults and snapshots are imperative anyway, and every change pays for a plan. |

### How modules load

| Way | Good at | Costs |
|---|---|---|
| Compiled in, a binary built and cached per repository, as Mage, xcaddy and xk6 do (decided) | Plain Go, checked against Virga's API at build time, one static binary, `go.sum` pins every module. | A Go toolchain to build. A rebuild per change, seconds and cached. Start with a plain `go run ./virga`, add the cached build when a second repository uses it. |
| External commands (also) | Any tool in any language, scripts you keep for now. | No model, no plan, no dry run. Virga still checks the outcome. |
| Go's `plugin` package | Loads compiled code at runtime. | Refuses to load unless both sides were built with the same Go version and the same versions of every shared dependency. Linux, FreeBSD and macOS only. Unworkable for modules others share. |
| Interpreted Go, like Traefik's Yaegi plugins | No build step. | Every dependency is interpreted from source, the Incus client's tree included, slower and with gaps where the interpreter differs from the compiler. |
| Separate processes over gRPC, like tofu providers | Any language, crashes isolated, a versioned protocol. | A protocol to design and version, and a binary per module. Worth it only with many third-party modules. |

### The virga/ directory

**One directory, its own Go module.** `virga/` sits next to your HCL with its own `go.mod`, so the repository root doesn't become a Go project. tofu reads only `.tf` files in the root, so it never sees the directory.

**The repository pins Virga.** The installed `virga` command is a launcher. It finds `virga/` in the current directory or a parent, as git finds `.git`, and builds it if its sources, `go.sum` or the Go version changed since the last build. Then it runs that build. The Virga library inside is the version `virga/go.mod` asks for, not the launcher's, so a checkout from a year ago still runs the Virga it was written for.

**No Go without modules.** Without a `virga/` directory the launcher runs its own build with Virga's modules only. Someone who never writes a module never needs a Go toolchain.

**Tests in the same place.** `virga test` runs `go test` in `virga/` with the build tag that lets tests start the virtual cluster, so the scenarios and the modules they exercise build together.

## The outside world, later: fakes behind the same endpoints

Each outside-facing provider takes its endpoint and credentials from a variable, and the engine runs a fake on the test LAN. The module's code is the same, only where it points differs. For a typical homelab config:

- **router:** an OpenWrt x86 VM, the real thing for the openwrt provider.
- **dns:** a small fake of the part of the DNS provider's API the module uses. If the provider can't point elsewhere, the module stays out of app tests.
- **backups:** rest-server or MinIO as restic repositories, with a copy of a real snapshot for the restore rehearsal.
- **mail, UPS, ingress:** Mailpit for SMTP, NUT's dummy-ups driver, a tunnel server in a container standing in for a VPS.

## What the engine must know, learned the hard way

The appendix holds the exact values. These are the rules around them.

- A node killed seconds after a write loses its page cache: a probe syncs before a fault.
- A failed join leaves the node's certificate trusted, and a join answered with the FQDN as member name gets no LINSTOR pool. The satellite must be online before the join creates the pool.
- Removing a lost node must come before moving its OVN central in the config, or nothing says which raft server was its. A node that answers again isn't lost.
- LINSTOR's satellites and controller must match versions exactly, so the IncusOS release is pinned per environment.
- The Incus CLI reads YAML from a stdin that isn't a terminal and waits for it to end. The Go client avoids it.
- A lost node stays down until it's reinstalled, which is state the engine tracks.

## Dependencies: what Incus and IncusOS already use

Virga builds on the packages Incus and IncusOS publish, and the libraries they already depend on. Versions as of Incus's and incus-osd's `main` in December 2026.

### Incus's and IncusOS's own packages

| Package | What it is | For Virga |
|---|---|---|
| `lxc/incus/v7/client`, `shared/api` | The Incus REST client and its types | The substrate: VMs, snapshots, exec, file push, storage, networks, operations, events. It brings about 30 third-party modules with it, so a library Incus already uses costs Virga little. |
| `shared/cliconfig` | The incus CLI's remotes and certificates | `--cluster <remote>` uses the remotes the user already has, so Virga keeps no client config of its own. |
| `shared/cmd` | `RenderTable` for table, compact, csv, json, yaml and markdown, `FormatSection` | Incus's `--format` output and help sections, exactly as Incus renders them. |
| `shared/tls` | `GenerateMemCert`, `CertFingerprint` | The engine's client certificate for the `incus.yml` seed. |
| `shared/units`, `shared/osarch` | Size strings, architecture names | Node sizes like `3GiB` in the topology, and the host architecture when picking the image. |
| `shared/termios` | Raw terminal mode | `virga shell`, on top of the client's exec. |
| `incus-osd/api`: `seed`, `images`, the service types | IncusOS's API types, with no third-party dependencies | The seeds in A.5, and `images.Index` for the `index.json` in A.2. incus-osd has no tagged releases: pin the pseudo-version Incus's own `go.mod` pins, so the two agree. |

### Libraries Virga needs from the start

| Module | What it is | For Virga |
|---|---|---|
| `spf13/cobra`, `spf13/pflag` | CLI framework | The CLI in the Incus conventions: help, usage errors, completion. |
| `go.yaml.in/yaml/v4` | YAML | Seeds are YAML. |
| `golang.org/x/sync` | `errgroup` | Parallel installs, where one failure cancels the others. |
| `hashicorp/hcl/v2`, its `hclwrite` package | Edits HCL and keeps its formatting and comments | Placement edits in the seam. Neither upstream uses it. |

### Libraries a module needs, when it needs them

| Module | What it is | For Virga |
|---|---|---|
| `LINBIT/golinstor` v0.66.0 | LINSTOR's REST client, the one Incus's LINSTOR driver uses | The linstor module. It brings logrus, `x/time`, go-querystring, eventsource, http2curl and toml. |
| `ovn-kubernetes/libovsdb` v0.9.1 | An OVSDB client, the one Incus's OVN driver uses | The ovn module, once reading the databases needs typed rows. Incus's generated OVN bindings live under `internal/`, so Virga generates its own with libovsdb's modelgen. It brings prometheus `client_golang`, validator and rpc2. `ovn-appctl` through exec comes first. |
| `klauspost/pgzip` | Parallel gzip, used by Incus and incus-osd | Faster decompression of the multi-GiB IncusOS image. |

## Appendix: a virtual IncusOS node, as data

The exact values a virtual node needs, and what "ready" means. They're data: the engine decides how to apply them. Addresses, MACs and names in angle brackets come from the topology. IncusOS's own tests create VMs too, in `incus-osd/tests/incusos_tests/incus_test_vm` of the incus-os repository.

### A.1 Host

| Needs | Why |
|---|---|
| `/dev/kvm`, readable and writable | The nodes are KVM virtual machines. |
| An Incus daemon with the QEMU driver and UEFI firmware, local at first, see A.9 for a remote one | It runs the VMs. Virga talks to it through the Incus Go client. |
| swtpm | Incus starts it for each VM's TPM, which IncusOS requires. |
| A btrfs storage pool: an existing one, or a loop-backed one Virga creates, which needs only btrfs-progs next to the daemon, on any host filesystem | A layer is a snapshot of every member at once, taken and restored often. btrfs snapshots are copy-on-write and instant. See A.3. |
| Firmware that reports a Secure Boot state | See A.4. |

### A.2 The IncusOS image

1. Read `https://images.linuxcontainers.org/os/index.json`.
2. Take the first entry of `updates` whose `channels` include `stable`, or the one whose `version` is pinned.
3. From its `files`, take the one with `component` `os`, `type` `image-raw` and the host's architecture, as `uname -m` names it.
4. Download it, check its `sha256`, decompress it (gzip), cache it by version.
5. Pin that version for the environment. Every node of a cluster installs the same one, and LINSTOR needs its satellites at one exact version.

A node's install medium is that image with a tarball of its seed files written into it, what IncusOS's `flasher-tool --image=<image> --seed=<tarball>` does. flasher-tool reads regular files only, not links.

flasher-tool writes the tarball at byte offset 2148532224 of the raw image (2 GiB plus 1 MiB), in `incus-osd/cmd/flasher-tool/main.go`. That code is in `package main`, so Virga can't import it. The offset follows IncusOS's image layout, so check it against the image's partition table: a layout change then fails loudly instead of overwriting part of the image.

### A.3 Project, pool and network

```
project <name>
  features.profiles: "true"
  features.storage.volumes: "true"
  features.networks: "false"

storage pool <name>, an existing btrfs pool, or one Virga creates
  driver: btrfs
  size: 200GiB      # loop-backed, a btrfs image file under /var/lib/incus/disks/

network <bridge>, type bridge, plays the router: NAT, DNS and DHCP
  ipv4.address: <gateway>/24
  ipv4.nat: "true"
  ipv4.dhcp.ranges: <a range clear of the node addresses>
  ipv6.address: none
  bridge.mtu: "9000"
  raw.dnsmasq: dhcp-host=<mac>,<address>
```

#### Pool drivers

Virga reaches the pool only through the Incus API, so it has no code for any driver. The driver decides how fast a layer is taken and restored, and Virga checks it and accepts btrfs only at first. ZFS and thin LVM snapshot as cheaply and likely work unchanged, they're accepted once a run on each proves it. `dir` works through the same API but copies every VM disk with dd at each snapshot and restore, hundreds of GiB for a cluster, so it stays out. On an IncusOS host Incus refuses loop-backed pools, and only an existing pool works.

#### Network

The bridge needs MTU 9000 for OVN's Geneve tunnels, its southbound raft never settles at 1500. A fixed lease in `raw.dnsmasq`, one line per instance, keeps the address of anything the config reaches by IP, a LINSTOR controller for one, across restores.

### A.4 One VM per node

```
instance <node>, type virtual-machine, created stopped
  limits.cpu: "2"
  limits.memory: 3GiB
  security.secureboot: <per host>
  systemd.credential.fully-enable-incus-agent: "true"

devices
  root      disk  pool <pool>, size 50GiB
  vtpm      tpm
  eth0      nic   network <bridge>, hwaddr <pinned MAC>
  <drive>   disk  a block volume on <pool>, one per data drive

snapshot "empty", taken before the first start
```

#### Memory

A node with LINSTOR and OVN uses 1.1 to 1.8 GiB of its 3 GiB.

#### The agent credential

incus-osd enables incus-agent when the systemd credential `fully-enable-incus-agent` exists. It's how the engine runs commands and reads journals on a node. Real nodes have no agent, a difference the seam owns.

#### Drive names

A block volume attached as a disk shows up as `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_<device name>`, so seeds and storage config name drives by id, as they do on hardware.

#### Secure Boot

IncusOS needs firmware that reports a Secure Boot state. With `security.secureboot=false` some hosts' firmware doesn't, the agent never comes up, and the console shows `Unable to determine SecureBoot state`. Then it has to be `true`. Detect it from the console, or make it a host setting.

#### The empty snapshot

It holds a blank disk, TPM state and firmware variables. Restoring it before an install gives a clean machine without recreating the VM, which would delete its other snapshots. The restore also brings back the config the VM had then, so `security.secureboot` is set again after it.

### A.5 Seeds

`install.yml`:

```yaml
target:
  id: scsi-0QEMU_QEMU_HARDDISK_incus_root
  bus: scsi
```

`network.yml`:

```yaml
dns:
  domain: <domain>
  hostname: <node>
  nameservers:
    - <gateway>
time:
  timezone: <timezone>
interfaces:
  - name: uplink
    hwaddr: <pinned MAC>
    addresses:
      - <address>/24
    routes:
      - to: 0.0.0.0/0
        via: <gateway>
    roles:
      - management
      - cluster
      - instances
```

`incus.yml`, no defaults, the bootstrap creates storage and networks itself:

```yaml
apply_defaults: false
preseed:
  certificates:
    - name: <name>
      type: client
      certificate: |
        <the engine's client certificate>
```

`update.yml`, a snapshot keeps its IncusOS version, updating is an operation of its own:

```yaml
auto_reboot: false
channel: stable
check_frequency: never
```

`applications.yml`:

```yaml
applications:
  - name: incus
  - name: incus-linstor   # only where LINSTOR is used
```

`services.yml`, only where OVN is used:

```yaml
version: "1"
ovn:
  enabled: true
  database: <the OVN southbound database, set as ovn-remote>
  tunnel_address: <address>
  tunnel_protocol: geneve
```

### A.6 Installing a node

1. Stop the VM if it runs, restore its `empty` snapshot and set `security.secureboot` again. IncusOS refuses to install over an earlier attempt.
2. Attach the install medium as a disk with `io.bus=usb` and `boot.priority=10`, and start the VM.
3. Wait for the agent, which comes up within a minute of a boot. After 5 minutes, read the console log and look for the Secure Boot message from A.4.
4. Wait for `IncusOS was successfully installed` in the incus-osd journal of the current boot (`journalctl -b -u incus-osd -o cat`). Fail at once if the VM stops. After 20 minutes, show the journal's last 20 lines and fail.
5. Stop the VM, 120 s gracefully then forced, remove the install disk, start it, wait for the agent, then for `System is ready` in the same journal.

An install takes close to three minutes, so the nodes install in parallel.

### A.7 Ready

- **Every node:** `System is ready` in its incus-osd journal of the current boot.
- **The cluster:** the member list answers within 30 s and every member is `ONLINE`.
- **Storage:** every pool's status is `Created` on every member, read per member from `/1.0/storage-pools/<pool>?target=<member>`. A member retries a pool it couldn't start every 15 seconds, and a LINSTOR pool waits for its controller.
- **LINSTOR, where used:** the controller answers `linstor controller version` within 10 s.
- **OVN, where used:** on every central, `ovs-appctl -t /var/run/ovn/ovnnb_db.ctl cluster/status OVN_Northbound` and the same for `ovnsb_db` and `OVN_Southbound` show a leader, and as many servers as there are centrals.

Poll every 10 seconds. Print what's still missing whenever that changes, and give up after 15 minutes.

### A.8 Stopping, starting, snapshots

- Stop the workloads that hold DRBD volumes first, or a member can hang for the whole timeout. Then stop every member in one call with a 300 s timeout, and force the ones still running.
- Snapshot every VM and every volume attached to it under the same name, while all are stopped.
- Stopping every member at once makes some database role handovers fail. After a start, a stand-by member that logs `Failed to get leader cluster member address: context deadline exceeded` stays stuck until its Incus restarts: `systemctl restart incus` on it, through the agent.

### A.9 CI, later

- **Preferred: a self-hosted runner** with KVM and an Incus daemon. To Virga it's just another host, and it's how Incus and IncusOS run their own VM tests.
- **Hosted runner, VMs on a remote Incus server:** works with any CI and an unprivileged runner. It needs a network path to the Incus API and a client certificate limited to one project.
- **Hosted runner with nested KVM,** such as GitHub's Linux runners: best effort. Nested virtualization isn't officially supported there, memory and disk fit the three-node reference topology at most, and every run starts empty.
- **What keeps the last two open:** the substrate takes any Incus server and never a host path, so install media is uploaded through the API as a custom volume. The workspace reaches the virtual cluster's API by a path it hides, the host's route locally and a network forward or a container on the test network remotely. Layers export to files and import from them for CI caches. Node sizes come from the topology, and every run gets an Incus project of its own.

## First steps for the new repository

Virga's own repository carries a reference topology from the start, deliberately unlike the first real user config (four nodes with LINSTOR and OVN): three nodes on plain ZFS, no LINSTOR or OVN. Steps 1 to 5 run against it, so the real config is the second topology, not the first. A third with different storage, Ceph for one, is the bar for calling it general: it proves Virga isn't one user's config in disguise.

1. **One machine:** create a VM, install IncusOS from typed seeds, snapshot, restore, boot again with its TPM state intact. In Go, against the Incus client, proven by `go test`.
2. **The model and status:** observe a cluster into a typed model, readiness as checks, a diagnosis on every timeout. Point it at the real cluster read-only too.
3. **The module interface, incusos and cluster first:** N nodes installed in parallel, formed and joined, decide steps unit-tested against recorded models.
4. **The layer cache:** content keys, restore by key, rebuild only what changed.
5. **Remove and update, then bindings:** a module's part in another's operation, external commands, and by hand.
6. **Then the first real user config:** the linstor and ovn modules, its adapter with the seam and its own modules, and a node-loss scenario as the first Go test against it. Where the config has its own tooling for an operation, bind it as an external command first and the module second, and compare until they agree.

## Where the later designs depart from this one

This table was a section of `docs/SPEC.md` until 2026-12-29. It lists where the specification of that day departs from this design.

| DESIGN.md says | SPEC.md says | Why |
|---|---|---|
| A node's install medium is a copy of the raw image with its seed written in (A.2). | One shared install ISO and a seed ISO per node ([Installing IncusOS](2026-12-29-installing-incusos-design.md)). | IncusOS reads a seed from a `SEED_DATA` device, so the engine needs no host path and no image copy per node. The raw image is built for USB sticks only. |
| Pinning the image version pins the environment (A.2). | The pin is an update channel no release carries, with a release store and a mirror on the test LAN ([Releases](2026-12-29-incusos-releases-design.md)). | IncusOS always installs the newest applications on its channel, whatever the image's version. |
| Read `index.json` (A.2). | Read `index.sjson`, the signed index. | It's the one nodes verify, and the mirror must serve it unchanged. |
| An OS update stages, orders, evacuates and reboots. | Staging is a phase of its own that already updates and restarts Incus, then the members roll ([incusos](2026-12-29-module-incusos-design.md)). | An update check applies application updates at once. Only the OS waits for the reboot. |
| The plan is printed before anything changes. | A dry run, a run on a real cluster, a resume and a detached run list the plan first. A first run on an environment prints each entry as it ends instead ([Logging and error reporting](2026-12-29-logging-and-errors-design.md)). | The listing is what a confirmation is given on, and an environment asks for none. Its lines as each entry ends say the same, and output stays quiet. |
| A plan has gates and steps. | It also has waits, postconditions and notes, and hooks can constrain the order among members ([Operations](2026-12-29-operations-design.md)). | The update needs a condition to hold again before each reboot, and LINSTOR decides which member reboots when. |
| Storage pools are in the platform layer. | A member's local pools come with its join, so they are in `clustered`, and so is LINSTOR, whose Incus pool each join answers for ([linstor](2026-12-29-module-linstor-design.md)). `platform` holds OVN and your infrastructure code ([cluster](2026-12-29-module-cluster-design.md)). | Incus asks a joining member for its value of every pool's member-specific keys, so the pools exist before the joins. |
| A node is ready when its journal says `System is ready` (A.7). | Ready is `system_is_ready` on its IncusOS API, reached by one of three routes ([Installing IncusOS](2026-12-29-installing-incusos-design.md) and [incusos](2026-12-29-module-incusos-design.md)). | Real nodes have no agent to read a journal through. incus-osd has no network listener of its own, so the API comes through Incus or the fallback listener. |
| A whole-cluster stop is the engine's (A.8). | It is the cluster module's `poweroff` and `poweron`, which `virga env stop` and `start` run through `op.Power`, an interface the engine defines and the module implements ([cluster](2026-12-29-module-cluster-design.md)). | One procedure for real and virtual clusters, exercised by every layer build. |
| Stop every member in one call with a 300 s timeout, and force the ones still running (A.8). | Each member is powered off through its own IncusOS API, one after the other with the database leader last, within 15 minutes each. Machines still running after the power-off are stopped through the host ([Environments](2026-12-29-environments-design.md) and [cluster](2026-12-29-module-cluster-design.md)). | Only the IncusOS API reaches a real member, and stopping every member at once makes some database role handovers fail, as A.8 says. |
| Restart a member's stuck Incus with `systemctl restart incus`, through the agent (A.8). | `POST /1.0/applications/incus/:restart` on its IncusOS API, for a member that isn't `Online` or whose pools weren't all read, and whose journal has the line ([cluster](2026-12-29-module-cluster-design.md)). | Operations never use the agent ([Real clusters](2026-12-29-real-clusters-design.md)), and the same remedy works on hardware. |
| A plan and its safety gates are pure functions of the model (Decide). | A gate may also read which steps an earlier run of its operation began, from the record's log ([Operations](2026-12-29-operations-design.md)). The power-off's steps and last wait read that too, and which members this run asked, which its postcondition reads as well. The steps that power a member off and the last wait are no function of a model, since each asks a probe that dials the members' own addresses ([cluster](2026-12-29-module-cluster-design.md)). | A resume of a power-off finds members `Offline` that it powered off itself, and only the record says so. A member that doesn't answer isn't off unless it was asked. |
| `--format csv\|json\|table\|yaml\|compact` on every list and show (Incus's conventions). | A show prints `yaml` or `json`, `yaml` by default ([Command line interface](2026-12-29-cli-design.md)). | A show's document is nested and has no table form, and Incus's own show commands print YAML. |
| Exit codes are 0 done, 2 refused with nothing changed and 1 failed (Where Virga differs). | `virga operation wait` also exits 3 when its timeout passes with the operation still running ([Operations](2026-12-29-operations-design.md) and [Command line interface](2026-12-29-cli-design.md)). | A script that waits in pieces loops on 3, and `wait && next` can't take a timeout for done. |
| A lost member is offline, and nothing answers at :8443 (Decide is where the knowledge lives). | It is `Offline` or in a maintenance status, and nothing answers for it at its address or on its IncusOS API by any route, its fallback listener included ([cluster](2026-12-29-module-cluster-design.md)). | Incus reports a maintenance status before it looks at the heartbeat, so a member that dies evacuated keeps it. A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. |
| By hand, the test pauses and opens a shell (Operations observe, decide, then act). | The test prints the plan as a runbook and waits for `virga env continue`, and `virga env shell` opens the shell ([The harness](2026-12-29-harness-design.md)). | A test under `go test` has no terminal of its own, and a person and an agent end the pause the same way. |
| A scenario keeps the cluster as a named layer once its lost node is removed, `c.Snapshot(t, "node-1-lost")` (Tests are plain Go). | No layer is taken while a node is lost, so the node is reinstalled first ([Layers and the cache](2026-12-29-layers-design.md)). | A layer doesn't keep the list of lost nodes, and its restore would start the dead node's machine from its disk as the kill left it. A layer that keeps the list is further work ([Further work](../../ROADMAP.md#further-work)). |
| The staged copy is the checkout's working tree as it is (The seam). | It is what git lists, tracked files and untracked ones that aren't ignored, and leaves ignored files out ([Working with your HCL](2026-12-29-seam-design.md)). | An ignored file may hold a secret, and only git's ignore rules tell it from a source file. |
| An override file swaps the backend and the providers (The seam). | It swaps the backend alone, and your provider block takes the cluster's remote name and address from inputs ([Working with your HCL](2026-12-29-seam-design.md)). | By contract your code reads everything environment-specific from inputs, so there is no provider left to swap. |
| A scenario applies the code with `c.Apply(t)` (Tests are plain Go). | An apply is an operation, `tofu.Apply`, which a scenario runs with `c.Do` ([tofu](2026-12-29-module-tofu-design.md) and [Working with your HCL](2026-12-29-seam-design.md)). | Bindings, refusals and `c.Fails` work on it as on any other operation. |
| The repository's state module drops a removed member's tofu entries (Operations are Go modules). | Nothing cleans the state ([Phase 13c: a node of a cluster with LINSTOR is replaced](2026-12-28-phase-13-a-node-is-replaced-design.md#phase-13c-a-node-of-a-cluster-with-linstor-is-replaced)). | The provider drops them at its next refresh, and the roots of the examples import the network of a member that joined again ([Assumptions about upstream](../../UPSTREAM.md)). |
| LINSTOR, OVN and the seam are proven on the first real user config, its own tooling bound first and the modules second (First steps). | They are proven on the examples under `examples/` ([Roadmap](../../ROADMAP.md)). | An example is a complete repository that anyone can run and copy. |
| The bridge needs MTU 9000, since the southbound raft never settles over Geneve at 1500. | The centrals are on the LAN and not behind a tunnel, and OVN runs with 1500 under its tunnels ([The substrate](2026-12-29-substrate-design.md) and [ovn](2026-12-29-module-ovn-design.md)). | A central on an OVN network would need itself to start. |
| Bootstrap switches the members' OVN service on, by the seed `services.yml` (A.5). | It comes on in the layer `platform`, by a step for each member, once the centrals run ([ovn](2026-12-29-module-ovn-design.md)). | The service needs the centrals' addresses, and no join needs OVN. |
