# The harness

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

## Bindings

A scenario asks for an operation by its intent, and a binding says who carries it out. The key of a binding is the operation's value:

```go
var bind = harness.Bindings{
	backup.RestoreLINSTOR: harness.ByHand,
	incusos.Update:        harness.Command("./scripts/update.sh"),
}
```

| Binding | Who carries it out |
|---|---|
| none | the operation as its spec declares it, a plan or its own command. A command's relative path is resolved against the adapter's directory, as the `virga` binary resolves it, whichever package below it the test is in. |
| `harness.Command(path)` | that external command. A relative path is resolved against the working directory of the test, which `go test` sets to the test's package. A file that isn't there fails the test. |
| `harness.ByHand` | you. The test pauses until you say you're done. |

Whoever carries it out, the engine builds the operation's plan. With a command or by hand it uses the plan for its postconditions and its notes only, [Operations](2026-12-29-operations-design.md). It evaluates no gate and runs only the steps that keep a fact, [Operations](2026-12-29-operations-design.md), so a refusal is the command's own, its exit code 2. A script is then tested as an operator runs it, with nothing of Virga's in front of it, except that a start of the environment first waits until the gates of the poweron's plan hold, [Environments](2026-12-29-environments-design.md).

The bindings apply to `c.Do`, `c.Refused` and `c.Fails`. A command that is bound also carries its operation out wherever the harness runs it itself: in the build of a layer, whose key has the command's file, [Layers and the cache](2026-12-29-layers-design.md), and in each power-off and power-on that `harness.Start`, `c.PowerCycle` and `c.Snapshot` run, [Environments](2026-12-29-environments-design.md). So a repository that powers its cluster off and on by scripts of its own runs them in its layers' builds too. An operation bound to `harness.ByHand` goes by its spec there, since nobody waits at a layer's build.

The adapter's directory is the nearest one with a `go.mod`, from the test's package up. Without one, as for a test binary run somewhere else, `harness.Start` fails the test when an operation of the setup has a command with a relative path, and goes on otherwise.

## Scenarios

A scenario is a Go test. Its steps are `t.Run` subtests, and a failed step leaves the environment as it was for a look. Scenarios sit behind the build tag `virga`, so a plain `go test ./...` stays fast.

The module list and the topology are one value that `main` and the tests share:

```go
// virga/main.go
//go:embed topology.yaml
var topologyYAML []byte

var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered},
}

func main() { virga.Run(setup) }

// virga/remove_test.go
//go:build virga

func TestRemoveLostNode(t *testing.T) {
	c := harness.Start(t, setup, cluster.Clustered, nil) // restored by key, or built
	p := c.Probe(t, "node-2")

	c.Kill(t, "node-1")
	c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))
	c.Do(t, cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"}))

	c.Eventually(t, cluster.Healthy)
	p.Check(t, probe.MarkerIntact)
}
```

| Call | What it does |
|---|---|
| `harness.Start(t, setup, layer, bindings)` | takes the environment's lock, restores the layer by its key or builds it, [Layers and the cache](2026-12-29-layers-design.md), and starts the cluster. A named layer, `layer.Named(name, below)`, is restored by its whole key and never built. The lock is released when the test ends. |
| `c.Do(t, intent)` | carries out an operation through its binding and checks its postconditions |
| `c.Refused(t, intent)` | expects the operation to be refused, with nothing changed, and returns the refusal |
| `c.Fails(t, intent)` | expects it to fail midway and returns the unfinished operation. Its `Resume(t, intent)` goes on with it, [Operations](2026-12-29-operations-design.md), given an intent of the same operation with the record's positional arguments, whose flags replace the recorded ones. An operation a command or a person carries out keeps no record, so `c.Fails` fails the test for one. |
| `c.Eventually(t, check)` | waits for a check, as a wait in a plan does, [Operations](2026-12-29-operations-design.md), 5 minutes at most |
| `c.Check(t, check)` | asserts a check on one observation |
| `c.Status(t, module)` | observes once, calls the `Observe` of the module's status and returns what `virga <module> status` shows: the header and the rows of the table and the lines under it, the module's differences from the topology last, [The module interface](2026-12-29-module-interface-design.md). The report's `Text(label)` gives the texts of the lines with one label. It fails the test when the observation or that `Observe` fails. A test offers a release with `c.Offer` first, as before an update. |
| `c.Differences(t)` | observes once and returns the lines that `virga status` shows under its checks, the differences between the topology and the cluster that fail no check, [The module interface](2026-12-29-module-interface-design.md#differences-from-the-topology). It returns nil when there is none, and fails the test when the observation fails. |
| `c.PowerCycle(t)` | powers the cluster off and on again, as `virga env stop` and `virga env start` do, [Environments](2026-12-29-environments-design.md). It fails the test when either half does. |
| `c.Kill`, `c.Start`, `c.Reinstall` | faults, [Faults](2026-12-29-faults-design.md) |
| `c.Probe(t, node)` | starts a probe on a member, below |
| `c.Offer(t, release)` | offers the cluster a release: the mirror serves it as the newest on its channel, `stable` before any other, and each node that isn't lost follows it on that channel, [Releases](2026-12-29-incusos-releases-design.md). A line names the channel. The mirror serves until the test that called `harness.Start` ends. |
| `c.Snapshot(t, name)` | stops the cluster, keeps it as a named layer later tests start from with `harness.Start(t, setup, layer.Named(name, below), bindings)`, and starts it again, [Layers and the cache](2026-12-29-layers-design.md). It replaces what the name had on that layer. |
| `c.Placement(t, fn)` | sets attributes of the placement file for the test's run, [Working with your HCL](2026-12-29-seam-design.md). A later edit of an attribute replaces an earlier one. It fails the test at the call when the setup has no seam manifest or the manifest no placement file, when the repository doesn't pass the check of [Working with your HCL](2026-12-29-seam-design.md), and when an attribute isn't in the file or isn't a plain string. |

- **Tests run one at a time.** `virga test` runs `go test` with the tag, one package at a time, and the environment's lock refuses a second run.
- **The environment is the topology's,** unless `VIRGA_ENV` names another. It can name a virtual cluster only. `VIRGA_POOL` and `VIRGA_SECUREBOOT` give the host settings when a run creates the environment, and a run finds the second itself when it is unset, [The substrate](2026-12-29-substrate-design.md). `VIRGA_RELEASE` names the release to build on, [Environments](2026-12-29-environments-design.md), `VIRGA_CHANNEL` names the channel whose newest a new environment takes when none is named, `stable` when it is unset, `VIRGA_REUSE_STALE` restores a stale layer, [Layers and the cache](2026-12-29-layers-design.md), and `VIRGA_REPLACE` replaces work done by hand, [Environments](2026-12-29-environments-design.md). An environment named `local` or `images` fails the test, [Environments](2026-12-29-environments-design.md).
- **`harness.Start` checks what the binary checks.** It fails the test when the topology has a section for a module the setup lacks, when the setup's layers don't pass the check of [Layers and the cache](2026-12-29-layers-design.md) or its seam manifest that of [Working with your HCL](2026-12-29-seam-design.md), for a layer that isn't one of them or a named layer whose layer below isn't, for `empty`, whose machines have no system to start, and for a zero `layer.Layer`. Its refusal for a binary that can't tell its code, or for a layer that has no key because the repository can't be staged, names `VIRGA_REUSE_STALE`, which can still restore there.
- **A run's lines go to the output of the test that made the call,** a subtest's to that subtest, and its lock names `go test` and the test. A failure once the run has started ends with the path of the run's log, and so does a failure of the run's cleanup.
- **A failure prints the diagnosis** of [Logging and error reporting](2026-12-29-logging-and-errors-design.md), unless a wait's timeout printed it already, and the command that opens a shell on the environment. Every call on the running cluster fails this way, `c.Check` and `c.Eventually` included, and so does a check of a probe.

## The probe

A probe is a small workload that proves data survived. `c.Probe(t, node)` starts a container on that member with a volume from one of the cluster's pools, writes a marker to the volume and syncs it. `probe.MarkerIntact` reads it back, and `probe.Gone` holds once the cluster has neither the container nor its volume, as after a forced removal of its member.

- **It syncs before it returns,** because a node killed seconds after a write loses what was still in its page cache.
- **Its image is Virga's own,** built and uploaded by the engine: one static binary as the container's only process. Nothing is pulled from an image server, so a test doesn't depend on one. The image is uploaded once, when the cluster lacks it, and Incus's fingerprint of it has to be the engine's.
- **The binary is the running executable itself.** The engine packs its own executable into the image as `/sbin/init`, and started as a probe it does the probe's work and nothing else. There is no second binary to build or ship. It has to be statically linked, which `virga test` and `just test system` ensure with `CGO_ENABLED=0`, and the engine checks before it packs: a binary with an interpreter or a shared library is refused, and the error names `CGO_ENABLED=0`.
- **The container is `virga-probe-<node>`,** with no profile, its root disk and a custom volume of the same name at `/data` on the cluster's first pool by name, and `environment.VIRGA_PROBE=1`, which makes the binary the probe. Its process waits for a signal to stop and reaps its children. The marker is 16 random bytes in hex at `/data/marker`, written and read back by running the binary in the container through its member's own Incus.
- **An exec of the probe has a deadline,** 30 seconds for its connection, its operation and its output, so a check on a member that is down fails within it and names the member, never as a marker that differs.
- **The probe's process ends its output with `probe: ok`.** An exec whose output lacks the line was cut short, and says so in place of a marker that differs.
- **A probe's check that fails** fails the test as the cluster's calls do, with the diagnosis and the log.
- **It is minimal on purpose:** a marker written, synced and read back. It has no check that one instance reaches another. A scenario asks its own app for that, as `examples/cluster-ovn` does.

## By hand

By hand, the test prints the plan as a runbook before it pauses: the gates as what to check first, `check first: <gate>`, each step's `Say` line in order, numbered, without the steps that keep a fact, which Virga has run by then, each wait with its deadline, and the postconditions, `then Virga checks: <postcondition>`, that it checks when you return. Someone learning to operate a cluster rehearses the real procedure against a cluster that can be thrown away.

The test then waits until `virga env continue` is run. A test has no stdin to ask on, and this way a person at a terminal and an agent finish the pause the same way. `virga env shell` gives a shell on the environment meanwhile.

- **The pause is on the project.** The test sets `user.virga.continue` to `waiting`, which replaces a `continued` left from before, prints `waiting for virga env continue <env>` and looks every 2 seconds for `continued`. It removes the key once it goes on, or when the test's context ends.
- **`virga env continue` refuses** with exit code 2 when no test waits on the environment, and says what a test that waits prints.
