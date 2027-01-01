# Layers and the cache

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed).

A layer is the state of a whole virtual cluster at one point of its build, kept as a snapshot of every machine and every volume attached to it, taken under one name while all of them are stopped. A test starts from the lowest layer it needs.

| Layer | What it holds | Built by |
|---|---|---|
| `empty` | the machines, their disks, TPM and firmware state, the test LAN | the engine |
| `installed` | IncusOS installed from seeds, every node ready, the release pinned | the engine |
| `clustered` | the cluster formed and every node joined with its local pools. It has no LINSTOR, whatever the topology. | `virga cluster bootstrap`, with the parts other modules have in it |
| `platform` | LINSTOR and OVN where used, and your infrastructure code. The reference topology has none. | the modules' operations and your code |
| a named layer | whatever a test left, under the name it gave | that test, or `virga env snapshot create` |

## Declaring a layer

`empty` and `installed` are the engine's. A layer above them is a value: its name, the layer below it and the intents that build it, in order.

```go
// package cluster
var Clustered = layer.New("clustered", layer.Installed, Bootstrap.With(BootstrapArgs{}))
```

- `clustered` is the cluster module's, since the engine imports no module.
- `platform` is declared in your adapter, [The adapter](2026-12-29-adapter-design.md), because what it builds is yours.
- The setup lists the layers a binary knows, so `virga env create --layer` and `virga env rebuild` can name them.
- A build ends with the cluster stopped and the snapshot taken.
- **A layer's name** is lower-case letters, digits and hyphens, starting with a letter. The binary checks the setup's layers when it starts, and `harness.Start` checks them too. A name listed twice or that is the engine's, a layer with no intent or with one no loaded module owns, a named layer, and a layer below that the setup doesn't list refuse to start with exit code 2.
- **A named layer that a test takes** is the value `layer.Named(name, below)`, which `harness.Start` is given to start from it. The setup doesn't list it, since nothing builds it.

## The key

A layer's key is a hash of the key of the layer below, the layer's data and the code that builds it. A layer is restored only when its key matches. Nothing is reused silently.

| Input | What it covers |
|---|---|
| the key below | everything the layer was built on |
| data | what the layer reads, below |
| code | every package reachable from what builds the layer |

| Layer | Its data | What builds it |
|---|---|---|
| `empty` | the topology without its `release` and `modules`, and the host settings | `hosaka.cc/virga/env` |
| `installed` | the release, and what the loaded modules add to each node's seeds, its applications and the name of its interface, [Installing IncusOS](2026-12-29-installing-incusos-design.md) | `hosaka.cc/virga/install` |
| a declared layer | the arguments of each intent, the file of each command that carries out an operation of the build, and the topology's section of each module that builds it. Where one of them works on the staged copy, [Working with your HCL](2026-12-29-seam-design.md), an input `file <path>` for each staged file too. | the module that owns each intent and every loaded module that takes part in one, itself or through another module's hook, [The module interface](2026-12-29-module-interface-design.md), and the same for the power-off and power-on of the module that implements `op.Power`, since every build ends with a power-off, [cluster](2026-12-29-module-cluster-design.md). Where one of them works on the staged copy, the package of each environment file's writer too. |

The code is what the layer actually depends on, package by package:

- **The packages** are those that build the layer and everything they import, listed with `go list -deps`.
- **`clustered` has the code of each loaded module that owns or takes part in an operation of its build.** These are the bootstrap with its joins, the power-off and the power-on. linstor takes part in them through its hooks. A module of the repository counts when it takes part in one of them, itself or through another module's hook. None of Virga's modules has such a hook in these operations. linstor's is for `virga incusos update` alone.
- **A package built from local source** is hashed by the content of the source and embedded files its build takes, test files left out. That covers your own modules, a replaced checkout, and Virga itself while it's being developed. [Working with your HCL](2026-12-29-seam-design.md) has what this means for a file git ignores.
- **A released module** counts once, whichever of its packages are reachable, with the hash `go.sum` records for it, which pins its contents and not only its version string. So does a vendored module. In a `go.work` workspace the hash comes from the `go.sum` of any of its main modules, and `go.work.sum` isn't read.
- **As the binary was built.** `go list` runs with the build's own `CGO_ENABLED`, and outside a workspace when the binary was built outside it, which Virga tells by a workspace module the build has at a released version. A binary built outside a workspace that none of its dependencies is part of, and run inside one, isn't told apart. Where another module of that workspace asks for a newer version of a shared dependency, the key has the newer version.
- **The standard library** counts as the Go version.
- **A command that carries out an operation of the build** adds the hash of its file. The operations of a build are the layer's intents and the power-off and power-on of the module that implements `op.Power`. The input is `command <path>` for a command that the operation's spec names, [The module interface](2026-12-29-module-interface-design.md), with the path as the spec has it, which [The adapter](2026-12-29-adapter-design.md) resolves. It is `the command bound to <module>.<operation>` for one that a scenario binds to the operation, [The harness](2026-12-29-harness-design.md). That one runs in place of the spec's, so the spec's adds nothing then. A file that can't be read fails the key, and `harness.Start` with it. A command bound to any other operation adds nothing, and neither does `harness.ByHand`.
- **A module that works on the staged copy** implements `seam.User`, and the copy is then data of each layer the module helps build. Such a layer's key takes the copy once the repository has passed the check of [Working with your HCL](2026-12-29-seam-design.md), and without that the layer has no key, below. A staged file's hash is of its mode and content, or of a link's target. An environment file isn't staged from your repository, so its content there is in no key, and the code that writes it is. A writer in the adapter's `main` package brings in everything that package imports. In `examples/cluster-basic` an edit to `main.tf` makes `platform` stale, `file main.tf changed`, and leaves `clustered` alone. In `examples/cluster-linstor` the module that works on the copy owns the operation that builds `platform`, and takes part in none of `clustered`'s. So the same edit leaves `clustered` alone there too, and so does an edit of that module.
- **What a layer's build stages is held to its key.** The key is taken before the build starts. Each staging of the build, [Working with your HCL](2026-12-29-seam-design.md), compares the files as they were copied, before the placement edits, with the ones in the key. On a difference its step fails and the build ends with exit code 1 and no snapshot. The error names the layer, the step and three files at most: `file main.tf changed since the layer's key was taken, so nothing was applied from the copy. Run virga test again, or virga env rebuild platform`. Either of the two builds the layer from the repository as it is then, on the highest layer below whose key matches, which is restored and not built again. `virga env create` run again refuses, since the environment is there. In a scenario that binds a command to any operation, [The harness](2026-12-29-harness-design.md), the error ends with `Run virga test again` alone. The CLI knows no binding, so its rebuild could build another layer.
- **So is each command that a layer's build runs,** one bound to an operation and one that an operation's spec names. Its file is hashed again right before it starts. When the key has another hash the command isn't run, its operation fails and the build ends as above: `the command bound to cluster.poweroff changed since the layer's key was taken, so it wasn't run. Run virga test again`, or `command <path> changed` for a spec's own, with the ending that a staging's error has. An edit while the command runs isn't noticed, though a shell reads a script as it goes.
- **An edit after a build's last staging and the end of its last command** doesn't touch the build. The next run finds the layer current or stale by the repository and the commands as they are then.

Editing an app module or a test leaves the cluster layer alone. Editing bootstrap, or a helper it imports, makes the cluster layer and every layer above it stale. A comment counts as an edit, which is the price of not parsing the code.

One function computes the keys, whoever asks, so the CLI and a test run on the same checkout get the same ones. The exception is a scenario that binds a command to an operation of a layer's build. The CLI knows no binding and builds the layer with other code, so one key for both would be wrong. To the CLI the layer that the scenario built is stale, `the command bound to cluster.poweroff is gone`, and `virga env snapshot prune` deletes it. [Limitations](../../ROADMAP.md#limitations) has what that costs.

- **In a source tree,** a process inside its main module's source, with a Go toolchain on the path, hashes with `go list`. The process is in the directory `VIRGA_DIR` names, and in its working directory when that isn't set. So a build the launcher made hashes its adapter wherever in the repository `virga` was started, [The adapter](2026-12-29-adapter-design.md). A test ignores `VIRGA_DIR` and uses its working directory, its package's. A test run is in a source tree, and so is a `cmd/virga` built and run from Virga's checkout.
- **A released binary** hashes nothing. It is one whose build info gives its main module a version that isn't `(devel)` and doesn't end in `+dirty`, and a hash for every dependency. Every layer takes the whole binary as its code: its main module at that version, each dependency with its hash, and the Go version. A clean build of a commit without a tag is one too. Go gives it a version made of the commit, `v0.0.0-20261225135655-b624e8c99e6f` for one, which says what its code is as exactly as a tag does.
- **Any other binary can't tell what it was built from,** and says why: `go list` fails in its source, with go's error, or gives no answer within 10 seconds, its source is there and no go tool is on the path, it was built in a `go.work` workspace and runs outside it, it was built from a tree with changes that weren't committed, or it is a development build run outside its source.

A binary that can't tell its code keys no layer. Every snapshot is stale and what changed is that reason alone. A restore needs `--reuse-stale`. A build or a prune is refused with exit code 2, and the error says to run it in the directory of its source code. `virga env create` refuses before it makes sure of the pool, so nothing has changed.

A repository that can't be staged, [Working with your HCL](2026-12-29-seam-design.md), does the same to the layers that need the staged copy and to no other:

- **A layer whose key takes the staged copy has no key,** and neither has a layer built on it. Its snapshot is stale and what changed is that reason alone, the refusal's own text.
- **`virga env snapshot list` shows it so** and isn't refused. It exits as it does for any stale layer.
- **A restore of it needs `--reuse-stale`.** Its build is refused with exit code 2, and so is a prune, which would delete a snapshot that may be current.
- **Every other layer is keyed as ever,** so `virga env snapshot restore clustered` works outside a checkout where bootstrap applies none of your code.
- **An interrupt while a key is taken** ends git's listing. It says nothing of the repository, so no layer is stale for it.

Taking a named layer, below, computes no key but its own, from the one the layer under it was stored with. So neither a binary that can't tell its code nor a repository that can't be staged stops `virga env snapshot create`. `c.Snapshot` fails the test in the first case, since it keys the test's code.

A named layer's key is a hash of its name, the key of the layer it was taken on and, for one a test takes, the code of the test binary that took it, since the steps that led to it are that code. Its manifest holds the release of the layer below.

- **The test binary's code** is every package of its test package and everything they import, its test files included, built with its tags, hashed as above.
- **`c.Snapshot(t, name)`** stops the cluster, takes the layer keyed with that code and starts the cluster again, [The harness](2026-12-29-harness-design.md).
- **`harness.Start` restores a named layer** only when its whole key matches, or with `VIRGA_REUSE_STALE` the newest of its name, and never builds one. Without such a snapshot it fails the test, says what changed, and that the test that calls `c.Snapshot` takes it.
- **One that `virga env snapshot create` takes** has no code in its key, only its name and the layer below. Where a test then looks for one of its own, what changed is that: `it was taken with virga env snapshot create, which keys no test's code`.
- **Taking one deletes the older ones,** the snapshots of the same name on the same layer that have another key, with a line for each. `virga env snapshot create` deletes one a test took too. If a delete fails, the new layer is there, and the error names the `virga env snapshot delete` that is left to do.
- **It is taken on a layer the setup builds.** On `empty`, whose machines have no system, on another named layer and on a layer the binary doesn't build, `virga env snapshot create` refuses with exit code 2 and `c.Snapshot` fails the test, before anything stops. An environment may hold one on `empty` from an earlier Virga. It counts as current, and `harness.Start` takes it only with `VIRGA_REUSE_STALE` and then waits for machines that never start.
- **No layer is taken while a node is lost.** A layer doesn't keep the list of lost nodes, [Faults](2026-12-29-faults-design.md), and its restore would start a dead node's machine from its disk as the kill left it. `virga env snapshot create` refuses with exit code 2 and `c.Snapshot` fails the test, before anything stops, and the refusal names the lost nodes and `virga env reinstall <node> <env>`.

## The manifest

Each layer has a manifest on the project, `user.virga.manifest.<layer>.<key>`: every input with its own hash, the code one local package or released module at a time, the release the layer was built on and the name of the nodes' network interface. In `examples/cluster-basic` `clustered`'s is about 9 KB and `platform`'s about 14. When a key doesn't match, the engine compares manifests and says what changed, "package hosaka.cc/virga/cluster changed" or "the topology changed", not just that something did.

The manifest also holds what the modules kept when the snapshot was taken, [The model and checks](2026-12-29-model-and-checks-design.md). The list of apps `poweroff` stopped is there, which `poweron` needs to start them again, and so is tofu's state, which the next apply starts from.

## Getting to a layer

`virga env create`, `virga env rebuild` and `harness.Start` bring an environment to a layer the same way. The layer's snapshot is restored when its key matches. Otherwise the highest layer below whose key matches is restored, and every layer from there up is built.

- **`empty` is the environment as `virga env create` makes it.** When its key doesn't match, or `virga env rebuild empty` asks for it, the environment is deleted with every snapshot it has, the named layers among them, and created again under its name, with a new id, on the same pool and with the same Secure Boot setting. A line says so, with what changed. `harness.Start` refuses that while the environment holds work done by hand, [Environments](2026-12-29-environments-design.md).
- **Every restore puts back** what the modules kept, the release the layer was built on and the name of the nodes' network interface, all from its manifest. A manifest without that name means `uplink`. A restore by key puts back the setup's topology too, so a build above it reads the module sections its key was made of. Until every machine is back, `user.virga.layer` names no layer, and the restored layer's keys are written in one update.
- **A layer is there** when every machine and every volume attached to it has its snapshot and the project its manifest. A snapshot that failed halfway leaves a layer that isn't there.

## Reusing a stale layer

Rebuilding the cluster layer costs minutes, and an edit to a comment in bootstrap doesn't need it. Reusing a stale layer is allowed, as a choice:

- **`--reuse-stale` applies to the layer asked for.** `virga env snapshot restore --reuse-stale` restores its snapshot whose key matches, else its newest whatever its key, and so does `harness.Start` with `VIRGA_REUSE_STALE`, which `virga test --reuse-stale` sets. A layer with no snapshot is built by key as always, and a stale layer below it is never built on.
- Every such restore prints the layer and what changed since it was built, from the manifest.
- `virga env rebuild <layer>` does the opposite and rebuilds a layer whose key still matches, from the highest layer below whose key matches.

## Where layers live

Layers are snapshots inside the environment, so an environment's layers go when it does. `virga env snapshot list` shows them, the newest first, with their keys, the layer each was taken on, when, whether each is current and which one the machines run from. It reads without starting a run, so it leaves no run directory. A named layer is current while the layer it was taken on is: the command line can't hash a test binary, so `list` and `prune` judge a named layer a test took by the layer below too. An environment keeps one snapshot per layer name and key, and of a named layer one per layer below.

A declared layer that the setup no longer lists isn't taken for a named one. Its manifest has the arguments of the intents that built it, so its snapshot is stale, `layer <name> is no longer one the setup declares`, and `prune` deletes it.

- `virga env snapshot prune` deletes every snapshot that isn't current, `empty`'s excepted, with its manifest, and whatever a snapshot that failed halfway left.
- `virga env snapshot delete <layer>` deletes a layer's snapshots, and with `--key` only those whose key starts with it. `empty` goes only with the environment.
