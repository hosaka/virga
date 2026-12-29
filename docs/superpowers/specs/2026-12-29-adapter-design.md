# The adapter

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

## The `virga/` directory

The adapter is a Go module in a `virga/` directory next to your infrastructure code, and the only code that knows your repository exists.

| In it | What it holds |
|---|---|
| `main.go` | the `virga.Setup` value: the module list, the topology, embedded from `topology.yaml`, the layers, and the seam manifest where there is one, [Working with your HCL](2026-12-29-seam-design.md) |
| your modules | whatever your setup needs: `backup/`, or `controller/`, which brings up the LINSTOR controller |
| `topology.yaml` | the topology, when it isn't built in Go, [The topology](2026-12-29-topology-design.md) |
| `*_test.go` | the scenarios and their bindings |
| `go.mod`, `go.sum` | the version of Virga and of every module, pinned |

It has its own `go.mod` so the repository root doesn't become a Go project, and tofu reads only the `.tf` files of the root, so it never sees the directory.

`virga init` creates one, has git ignore the install images beside it, and `virga test` runs its scenarios, [Command line interface](2026-12-29-cli-design.md).

## The launcher

The installed `virga` command is a launcher.

- **It finds `virga/`** in the working directory, its symlinks resolved, or in a parent, as git finds `.git`. A `virga` directory counts when it has a `go.mod`, Virga's own checkout excepted, whose module is `hosaka.cc/virga`.
- **It builds the directory on every start,** with `go build` and `CGO_ENABLED=0`, and Go's own build cache decides what is stale: the directory's packages, `go.sum`, the Go version, a local module that `go.mod` replaces a dependency with, such as a Virga checkout under development, and a `go.work` workspace. A build of `cmd/virga` with nothing changed takes 0.09 seconds on the reference machine.
- **It then runs the build in its own place,** with `VIRGA_DIR` set to the directory. The build is kept in the cache, [What Virga reads and writes](2026-12-29-files-design.md), one per directory, and two starts build one after the other.
- **A build that fails** prints Go's errors and exits 1, and the earlier build isn't run. An interrupted one leaves the earlier build whole. Without a go tool on the path it exits 2. What the go tool prints goes to stderr, so the command's stdout is its own.
- **The Virga library inside** is the version `virga/go.mod` asks for, not the launcher's. A checkout from a year ago runs the Virga it was written for. `virga --version` prints that version too, since the build in `virga/` answers it. Outside such a repository it prints the installed command's own. Where a checkout replaces the library it prints `(devel)`.
- **Without a `virga/` directory** it runs its own build, with Virga's modules only and without tofu, [tofu](2026-12-29-module-tofu-design.md). A released `virga` needs no Go toolchain there. With a `virga/` directory every command builds it first, and `virga init`, which makes one, runs the go tool too.

The launcher runs the code of the `virga/` directory it finds, whoever owns it, as `just` does with a justfile. A module runs with the cluster's admin certificate, the same trust as a tofu provider, and `go.sum` pins exactly what runs.

## External commands

An external command is glue for a script a user already has. It carries out one operation and Virga checks the outcome.

| It gets | How |
|---|---|
| the target | `INCUS_CONF` names a client configuration made for this run, whose default remote is the target cluster under the target's name. Its only other remote is the public image server, below. A script's plain `incus` commands then reach the cluster under test and nothing else. `INCUS_GLOBAL_CONF` names an empty directory inside it, so no system-wide remote is merged in, and `INCUS_REMOTE` and `INCUS_PROJECT` are dropped. |
| the operation's arguments | as JSON on stdin, then a newline |
| what it's part of | `VIRGA_OPERATION`, `<module>.<operation>`, and `VIRGA_TARGET`, which is `virtual` or `real` |

| It answers | Meaning |
|---|---|
| exit code 0 | done |
| exit code 2 | refused, nothing changed. The refusal is `the command <path> refused: <reason>`, the reason being the last of stderr's last 20 lines that isn't blank, or `it gave no reason on stderr`. |
| any other exit code | failed, with stderr's last 20 lines |
| a JSON object with a string `message` on a line of stdout | optional progress, printed as `command <path>: <message>` |

Every other line of its stdout and every line of its stderr goes to the run's log. It has no model, no plan and no dry run. That is enough because the postconditions are checked afterwards, whoever did the work.

- **The client configuration** is a directory `$TMPDIR/virga-incus-*`, mode 0700. `config.yml` has the target's remote: an environment's members online, the one that answered first ahead of the others, or before it is formed its first node by name that answers, and a real cluster's remote's own addresses. `client.crt` is the target's certificate. `client.key` is a symlink to the file the key was read from, so a killed run leaves no copy of a real cluster's key behind, and a 0600 copy only for a key that no file holds as it is: an environment's, one a remote holds itself, and one with a password, below. `servercerts/<remote>.crt` pins the cluster's certificate, an environment's as its node presents it and a real remote's as the client stored it. A real remote with none stored gets none, so the `incus` command verifies against the system's roots, as it does for that remote. A target named `local`, a remote the client keeps for itself, or `images`, the image server's, below, is refused with exit code 2.
- **It lists the public image server `images`** beside the target, `https://images.linuxcontainers.org`, as the Incus client's own first configuration does. `images:alpine/3.25` then resolves in a script, in `virga env shell` and for tofu's provider, which gets such a configuration too, [tofu](2026-12-29-module-tofu-design.md).
- **A client key with a password** is asked for at the terminal, `password of <file>: `, by every command that reaches the real cluster. An external command gets the decrypted key as a 0600 copy. Without a terminal, and with `--detach`, it is refused with exit code 2 and no record, and the refusal says how to get asked.
- **The directory is removed** when the command ends, however it ends. One that can't be removed fails the run, which names it, and after exit code 2 too, since a key is left in it. The command's line still says `refused`. From the moment an interrupt ends the run until the directory is gone, Virga holds SIGINT, SIGTERM and SIGHUP, so a second Ctrl-C does nothing for up to 10 seconds. A run that is killed or crashes leaves the directory behind, and with it the decrypted copy of a key with a password.
- **The command runs in the process's working directory.** Its own path, when it is relative, is resolved against `VIRGA_DIR`, and against the working directory when that isn't set, never from `PATH`, since a layer's key hashes the file at that path, [Layers and the cache](2026-12-29-layers-design.md). [The harness](2026-12-29-harness-design.md) has a scenario's.
- **It runs in its own process group.** A run that ends on SIGINT, SIGTERM or SIGHUP while the command runs sends SIGTERM to the group, so the command and every process it started end, and kills the command 10 seconds later if it hasn't. An interrupted scenario ends its command the same way, [Command line interface](2026-12-29-cli-design.md).
- **A process the command leaves behind** doesn't keep the run waiting. The command is done once it exits, and everything written to its stdout and stderr until then is read. Nothing reads them after that, so a write to either fails, which ends most programs. A process that is meant to stay sends its output elsewhere. When SIGINT, SIGTERM or SIGHUP ends the run before the postconditions hold, what is left of the command's group gets SIGTERM, unless it got one while the command ran, and no SIGKILL. A run that ends by itself sends it nothing and leaves it running.

## The API is v0

Once someone else writes a module, the model's types and the operation interface can't change freely. Virga's modules stay in Virga's repository and the API stays at v0 until three topologies run on it. The compiler checks every module against the API at build time, which is the main reason modules are compiled in.
