# Packages

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

The engine is a library, and the binary is a thin layer on it. Knowledge flows one way: an adapter imports the engine, modules import the engine and each other's public parts, and the engine imports no module.

| Package | What it owns |
|---|---|
| `substrate` | the host: projects, machines, volumes, snapshots, the bridge |
| `release` | the release store and the mirror |
| `seed` | seeds from IncusOS's types, the seed ISO, the raw install image |
| `install` | installing a node, telling when it's ready, and offering an environment a release |
| `topology` | the topology struct and its YAML |
| `model` | the core model, module parts, checks, recorded models |
| `plan` | gates, steps, waits, postconditions, sections, notes, the summary, and the order among members |
| `op` | operation specs, their arguments, a module's local commands and `op.Power` |
| `module` | the module interface, hooks and the order among modules |
| `runtime` | running a plan: confirmation, records, resuming, detaching, deadlines and the diagnosis. Carrying an operation out by an external command or by hand, and the client configuration either gets. Staging the workspace a step runs a tool in. Stopping and starting an environment, and bringing it to a layer. |
| `env` | environments: the project's keys, the lock, their life cycle, a layer's snapshots and manifests |
| `layer` | declaring layers, keys, manifests and hashing the code |
| `fault` | faults: killing, starting and reinstalling a node |
| `seam` | what git would commit of your repository, the seam manifest, the facts, the staged copy and placement edits, [Working with your HCL](2026-12-29-seam-design.md) |
| `harness` | scenarios and their bindings |
| `harness/probe` | the probe: its image, its container and its process |
| `adapter` | a repository's `virga/` directory: creating it, finding it, building it and running its scenarios |
| `cli` | the command tree, formats and help |
| `incusos`, `cluster`, `linstor`, `ovn` | Virga's modules |
| `tofu` | Virga's module that runs tofu on the staged copy, which a repository adds, [tofu](2026-12-29-module-tofu-design.md) |
| `internal/process` | running an external process in a group of its own until it exits: its output line by line, its interrupt and what it leaves running. `runtime` runs a command through it, and `tofu` runs tofu. |
| `internal/start` | the start of a command: the signals that interrupt it, its questions on the terminal and its exit code. `virga.Run` and `cmd/virga` both call it. |
| the root package | `virga.Setup` and `virga.Run` |
| `cmd/virga` | the launcher |
| `cmd/virga/internal/intake` | what `virga init --cluster` makes of a running cluster: the topology, its file with the comments, the report on the repository's roots, and the output. It is under `cmd/virga` because it imports the modules, which the engine doesn't. |

A commit's prefix is the package it changes, as CONTRIBUTING.md describes.
