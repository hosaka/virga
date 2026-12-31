# Command line interface

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

People and agents use the same CLI. It follows the Incus CLI's conventions, and every command explains itself, so an agent learns Virga by reading its help as far as its task needs.

The headings of a command's help are highlighted, as Incus highlights its own. They are plain text where stdout isn't a terminal, as for an agent or a pipe, and when `NO_COLOR` is set.

`virga --help` lists the loaded modules under `Modules:`, apart from Virga's own commands.

## The commands

The binary is built with a repository's modules, so its help lists exactly the operations that setup has.

| Command | What it does |
|---|---|
| `virga status` | the cluster's state, each loaded module's part and its checks. Under the checks a line names each difference between the topology and the cluster that fails none of them, [The module interface](2026-12-29-module-interface-design.md#differences-from-the-topology). Exit code 0 when it could observe, whatever the checks and the lines say. |
| `virga <module> status` | the status of a module that has one, [The module interface](2026-12-29-module-interface-design.md): a table with a row for each node, lines for what belongs to no single row, and the module's checks. A part that is empty is left out. It observes once and changes nothing. Exit code 0 when the cluster was read, whatever the lines and the checks say, and 1 when it couldn't be read or the status's own read returned an error. [linstor](2026-12-29-module-linstor-design.md#the-status), [incusos](2026-12-29-module-incusos-design.md#the-status) and [ovn](2026-12-29-module-ovn-design.md#the-status) have one. |
| `virga <module> <operation>` | an operation: `virga cluster remove node-1`, `virga incusos update` |
| `virga <module> <local command>` | a module's command that reaches no cluster, [The module interface](2026-12-29-module-interface-design.md): `virga incusos media node-1` |
| `virga <module> <check>` | a check: `virga linstor synced`. It observes once and prints `ok    <check>` or `fail  <check>: <reason>`, or with `--format json` or `yaml` its result as a document. Exit code 0 when it holds, 1 when it doesn't or the observation failed. A check that doesn't hold prints nothing on stderr. |
| `virga env create`, `delete`, `list`, `show`, `start`, `stop`, `shell`, `continue`, `unlock`, `reinstall`, `rebuild` | virtual clusters, [Environments](2026-12-29-environments-design.md) and [Faults](2026-12-29-faults-design.md) |
| `virga env snapshot create`, `restore`, `list`, `delete`, `prune` | an environment's layers, [Layers and the cache](2026-12-29-layers-design.md) |
| `virga release list`, `fetch`, `delete` | the release store, [Releases](2026-12-29-incusos-releases-design.md) |
| `virga operation list`, `show`, `log`, `wait`, `resume`, `abandon`, `delete` | operation records, [Operations](2026-12-29-operations-design.md). `wait` waits for an operation to end, one run with `--detach` for one. |
| `virga model record` | writes the observed model to a file, for a decide test |
| `virga test [flags] [-- <go test flags>]` | runs the scenarios in `virga/`, below |
| `virga init` | creates a `virga/` directory with one passing scenario, below. With `--cluster <remote>` it reads the topology from a running cluster. |

`virga env shell [name] [-- <command>...]` opens a local shell whose `INCUS_CONF` points at the environment's cluster, the same way an external command gets its target, [The adapter](2026-12-29-adapter-design.md). It is not a shell inside a node.

- **It says what the shell is for,** `incus in this shell reaches the virtual cluster in this environment. Try incus list, and exit to leave`, and runs `$SHELL`, `/bin/sh` when that is unset. A command after `--` runs in its place, which is how a script or an agent uses it. Without one, a stdin that isn't a terminal is refused with exit code 2, since a shell would wait on it.
- **Its exit code is the shell's or the command's own.** It is 128 and the signal's number for one a signal ended. SIGINT and SIGQUIT go from the terminal to the child, and Virga relays SIGTERM and SIGHUP to it, then removes the configuration once the child ends. A signal that comes before the child has started ends the command with exit code 2, and none ends it before the configuration is gone.
- **It takes no lock,** so it opens on an environment a test holds, one whose test waits on a person for one.

`virga env continue [name]` lets a test that waits on a person go on, [The harness](2026-12-29-harness-design.md), and refuses with exit code 2 when none waits. `virga env reinstall <node> [name]` reinstalls a node on the release the other nodes run, [Faults](2026-12-29-faults-design.md), and says how it joins again, `virga cluster join <node> --env <env>`, with `--wipe` for its drives. It refuses with exit code 2 while the other nodes run more than one release.

`virga init` creates `virga/` in the working directory, a Go module `<name>/virga` on Virga's own modules but tofu, [tofu](2026-12-29-module-tofu-design.md) and [The adapter](2026-12-29-adapter-design.md): the reference topology under the name, a `main.go` that embeds it, and one scenario, `TestClusterForms`. A comment at the top of `main.go` and of `topology.yaml` says what the file is for, and what to change in it to load another module or to describe a real cluster.

- **The name** is `--name`, else the working directory's name in lower case with every character other than a letter, a digit or a hyphen replaced by a hyphen. It starts with a letter or a digit.
- **`go.mod` asks for the version of the `virga` that runs.** One with no released version, a development build, needs `--virga <checkout>`, which replaces the dependency by that checkout. A clean build of a commit without a tag has a version, [Layers and the cache](2026-12-29-layers-design.md), and `go mod tidy` can fetch it once the commit is on the forge.
- **It then runs `go mod tidy`.** When that fails, the directory is removed and the exit code is 1.
- **It has git ignore install images.** `virga incusos media` writes one into the working directory, and one may hold a password or a key. So `virga init` appends the lines `# virga` and `*.img` to the `.gitignore` beside `virga/`, or creates the file. It changes nothing when a line of the file is `*.img` already. When the file can't be written, `virga/` is removed and the exit code is 1.
- **It refuses with exit code 2** a repository that has a `virga/` already, in the working directory or in one above it, a name it can't use, a `--virga` that isn't a checkout, and a machine with no go tool on the path.

`virga init --cluster <remote>` does the same with the topology of a running cluster in place of the reference topology, [Phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster). `main.go` loads incusos and cluster, and linstor and ovn when the cluster uses them.

- **It only reads the cluster,** with GET requests, so it asks for no confirmation.
- **The name** is `--name`, else the remote's name, changed by the rule above.
- **It refuses the same things before it asks the cluster.** It also refuses a remote that the client doesn't have, and a cluster that the topology can't describe, with every reason that it found.
- **The output says what is left to do:** the secrets that it left out of the topology, who creates each pool on a virtual copy, what the topology has no place for, and what the infrastructure code needs before it runs on a copy. The last line names the next commands.
- **The exit code is also 1** when the cluster, a node or LINSTOR's controller couldn't be read, and 2 for each refusal. In both cases nothing was changed.
- **It is a command of `virga` itself.** A binary built from a `virga/` directory refuses `--cluster` with exit code 2 and says to run the `virga` command.

`virga test` runs `go test` in the `virga/` directory, `-tags virga -count=1 -p 1 -timeout 120m -v ./...`, and what follows `--` after that, `virga test -- -run TestClusterForms` for one.

- **The tag** keeps the scenarios out of a plain `go test ./...`. One package runs at a time, since an environment belongs to one process, [Environments](2026-12-29-environments-design.md).
- **An interrupt** goes to `go test` and the test binary, and what is left of them 45 seconds later is killed. tofu alone gets 30 of them to save its state. The test binary ends without its cleanups, so the environment stays as it is, and the next run takes over its lock, [Environments](2026-12-29-environments-design.md).
- **It first ends what the scenario runs,** when it comes during `Start` of the harness or `Do`, `Refused`, `Fails`, `Resume`, `PowerCycle` or `Snapshot`, [The harness](2026-12-29-harness-design.md). An external command ends as in [The adapter](2026-12-29-adapter-design.md) and its client configuration goes, tofu ends as in [tofu](2026-12-29-module-tofu-design.md) and its state is kept, and a wait or a machine's stop or start is cancelled. Creating a machine, importing an ISO, and taking, restoring or deleting a snapshot can't be cancelled, so the interrupt waits until Incus is done with the one that runs. Another interrupt changes nothing meanwhile, under a plain `go test` too. During anything else a scenario does the test binary ends at once.
- **Its exit code is `go test`'s,** 1 for a scenario that failed, a build that failed, a flag `go test` doesn't know and an interrupt, and 2 for a flag's value it refuses. 2 is also Virga's own refusal before any test ran: a usage error, no go tool on the path, or no `virga/` directory: `this repository has no virga/ directory. Use virga init to create one`.

`virga test` takes neither `--cluster` nor `--env`, and `virga init` takes no `--env`, since it never reads an environment. A run's settings are the variables of [The harness](2026-12-29-harness-design.md).

A module is a noun and its operations, checks and local commands are its verbs. Where Incus has a verb for the same thing Virga uses it: list, show, info, create, delete, start, stop, restart. A module can't be named as one of Virga's own commands, `status`, `model`, `env`, `release`, `operation`, `init`, `test`, `help` or `completion`, and can't have two of its commands of one name. A binary built with such a module refuses to start with exit code 2 and says which.

## Flags

| Flag | On | What it does |
|---|---|---|
| `--cluster <remote>` | every command that reaches a cluster, and `virga init` | names a real cluster, [Real clusters](2026-12-29-real-clusters-design.md). `virga init` reads the topology from it. |
| `--env <name>` | the same commands but `virga init` | names a virtual cluster. The default is the topology's name. |
| `--format csv\|json\|table\|yaml\|compact` | every list, `virga status` and `virga <module> status` | Incus's formats, rendered by Incus's own code. `virga status` has its lines under the checks in `table` and `compact`, with the labels padded to one width, `json` and `yaml` have them in a field `lines`, a list of `label` and `text` that is left out when it is empty, and `csv` has the rows of the table alone. In a module's status `table` and `compact` have the table, the lines with their labels padded to one width, and the module's checks. `csv` has the rows of the table alone. `json` and `yaml` have the document of `virga status`, with the model that the status read into and the results of every module's checks, and beside them `lines`, a list of `label` and `text`. |
| `--format yaml\|json` | every show | a show's document, `yaml` by default. It is nested, so it has no table. |
| `-c` | every list | the columns |
| `--dry-run` | every operation | prints the plan and changes nothing |
| `--yes` | every operation | changes a real cluster without asking |
| `--detach` | every operation, and `virga operation resume` | plans and asks in the foreground, then carries the operation out in a process of its own and returns its id, [Operations](2026-12-29-operations-design.md). Not with `--dry-run`. |
| `--timeout <duration>` | `virga operation wait` | how long to wait for the operation to end, 5 minutes by default |
| `--layer <layer>` | `virga env create` | the layer to build to, `installed` by default, [Layers and the cache](2026-12-29-layers-design.md) |
| `--release <release>` | `virga env create`, `virga env rebuild` | the release to pin or build on, [Environments](2026-12-29-environments-design.md) |
| `--force` | `virga env stop` | stops every machine at once and runs no operation, [Environments](2026-12-29-environments-design.md) |
| `--key <prefix>` | `virga env snapshot delete` | deletes only the snapshots whose key starts with it |
| `--reuse-stale` | `virga env snapshot restore`, `virga test` | restores a stale layer, [Layers and the cache](2026-12-29-layers-design.md). `virga test` sets `VIRGA_REUSE_STALE` for the scenarios. |
| `--replace` | `virga test` | lets the scenarios replace work done by hand, the cluster and the layers taken of it, [Environments](2026-12-29-environments-design.md). It sets `VIRGA_REPLACE` for them. |
| `--name <name>`, `--virga <checkout>` | `virga init` | the topology's name, and the Virga checkout to build with, above |
| `--version` | `virga` alone | prints the version of Virga that runs, [The adapter](2026-12-29-adapter-design.md), without the `v` of its tag, and nothing else |

## Help

Every command has a one-line summary, a description, an Examples section and its exit codes. An operation's help comes from its spec, [The module interface](2026-12-29-module-interface-design.md), and names the loaded modules that take part in it. After the spec's description every operation has the same paragraph: it prints a plan first, a gate that isn't true refuses it, a real cluster needs a confirmation, and `--dry-run` stops after the plan.

The help is for someone who knows how operating systems and Incus work and hasn't seen Virga:

- **The first two paragraphs say what the command does and what it changes, stops or deletes,** and whether it asks first. Details follow, one topic per paragraph. `TestHelpWarnsFirst` in `cmd/virga` holds the commands that delete or stop something to this.
- **A word of Virga's own is explained in the text that uses it:** environment, layer, gate, postcondition, infrastructure. Words from inside Virga, such as seam or observation, stay out.
- **Sentences are plain and short,** 32 words at most, and a paragraph has 6 lines at most. `TestHelpIsPlain` in `cmd/virga` holds every command of every module of Virga to this. It isn't in `cli`, since the `go.sum` of each `virga/` lists what the tests of `cli` import.
- **A check's help says what it covers and what it leaves to other checks,** from its `Summary` and `Covers`, [The model and checks](2026-12-29-model-and-checks-design.md).
- **A command that reads a cluster says how.** It sends GET requests, and a module that runs commands for its part names them, `module.ExecDescriber`, [The model and checks](2026-12-29-model-and-checks-design.md).
- **`virga status --help` explains each column,** by the column's `Help`, [The model and checks](2026-12-29-model-and-checks-design.md). The help of a module's status does the same, and the help of the module's group names the status beside its operations and checks.
- **`virga incusos media --help` lists what `hardware` can have,** with an example that a test builds seeds from.

An error follows the same rules: what happened, why, and what to do about it.

## Where Virga differs from the Incus CLI

- **It never waits on a stdin that isn't a terminal.** Where a question would come, it refuses and says what gets past it, the flag that answers it for one.
- **A confirmation is the word `yes`.** Anything else, a stdin that ends or can't be read, and an interrupt at the prompt refuse the operation with exit code 2, and it leaves no record.
- **Exit codes mean something:** 0 done, 1 failed, 2 refused with nothing changed. With `--detach`, 0 means the operation goes on in the background. `virga operation wait` adds 3: the operation still ran when its timeout passed. A script can loop on it, and `wait && next` can't take a timeout for done. A refusal after something changed exits 1 and reads `refused after the environment changed: <reason>`: a gate or the check of your repository inside a layer's build, or a power-on that refuses once `virga env start` has started a machine. External commands follow the same contract, and the help of an operation one carries out says what each code means there. `virga env shell` and `virga test` pass on another program's code, above.
- **It never uses the Incus client's default remote,** [Real clusters](2026-12-29-real-clusters-design.md).
- **No subcommand takes `--version`.** Incus accepts the flag on each and ignores it there, so `virga cluster poweroff --version` would power the cluster off. Here it is a usage error. There is no `virga version` either, which in Incus shows a server's version beside the client's.
- **Long operations detach** and are waited for in pieces that fit a tool's time limit: `virga operation wait <id> --timeout <duration>` again for as long as it exits 3.
