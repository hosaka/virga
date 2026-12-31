# Virga

[![AI:W WRITE](https://img.shields.io/badge/AI-WRITE-grey?style=flat&logoSize=auto&labelColor=13171f)](https://0rwx.com)

One tool that runs the routine operations on Incus/IncusOS and tests your cluster on a virtual copy.

## Install

```bash
go install hosaka.cc/virga/cmd/virga@latest
```

Virga needs the Go toolchain to build a `virga/` directory in your repo for running tests on a virtual cluster but basic Incus operations can also work without it. On a machine without Go, download the newest binary from the [Releases](https://code.hosaka.cc/hosaka/virga/releases):

```bash
curl -fL --create-dirs -o ~/.local/bin/virga https://code.hosaka.cc/hosaka/virga/releases/download/latest/bin.linux.virga.x86_64
chmod +x ~/.local/bin/virga
```

For other supported systems a binary is also provided under the same link:

| System | Binary |
|---|---|
| Linux, x86_64 | `bin.linux.virga.x86_64` |
| Linux, aarch64 | `bin.linux.virga.aarch64` |
| macOS, x86_64 | `bin.macos.virga.x86_64` |
| macOS, aarch64 | `bin.macos.virga.aarch64` |

Please note that macOS binaries are built but are not actively tested on real hardware.

If you use [mise](https://mise.jdx.dev) to pin the tools of each repository, add Virga there. This needs Go too:

```bash
mise use --pin go:hosaka.cc/virga/cmd/virga
```

## Getting Started

Virga tests on virtual machines, so this needs Linux on x86_64 with KVM and an Incus server under the remote `virga`:

```bash
incus remote add virga unix://
```

In your infrastructure repository, or in an empty one:

```bash
mkdir my-cluster && cd my-cluster && git init
virga init
virga test
```

`virga init` creates `virga/` with a topology of three nodes and a first test. `virga test` builds that cluster on virtual machines and checks that it is healthy. It takes about 7 minutes and 12 GiB of memory, and the first run downloads an IncusOS release too.

`virga init` also adds `*.img` to your `.gitignore`, since an install image may hold a password or a key.

The cluster stays up for you to poke around, until the next `virga test` replaces it or you delete it:

```bash
virga status
virga env shell -- incus cluster list
virga env delete my-cluster
```

### From a running cluster

If your cluster runs already, `virga init` can read the topology from it. In the repository that has your infrastructure code, give the Incus remote of the cluster, `home` here:

```bash
virga init --cluster home
virga status --cluster home
virga test
```

`virga init` and `virga status` only read the cluster. `virga/topology.yaml` then has the nodes, their drives, the storage pools and the IncusOS configuration of each node. `virga status` compares that file with the cluster, and `virga test` builds a virtual copy. Before the first test, read the output of `virga init`. It says what your infrastructure code needs on the copy, and which storage pools Virga creates there.

Virga doesn't copy secrets. Each secret field that is set in the IncusOS configuration has the value `left-out-by-virga-init` in the file, and the output names the field. `virga incusos media`, which builds the install image of a node, refuses a node with such a field, so put the value in or remove the field first. The recovery keys of the nodes are neither copied nor named, because a new install makes its own.

The topology has no place for some of the IncusOS configuration, such as the logging. `virga init` names such configuration only where it differs from a plain install.

To find out later what changed on the cluster, run `virga init --cluster home` again in an empty directory outside the repository, and compare the two `topology.yaml` files. The comparison covers `hardware`, the IncusOS configuration of each node, which `virga status` doesn't compare.

## Modules

`virga init` loads the modules `cluster` and `incusos`. Virga has three more: `linstor` for LINSTOR, `ovn` for OVN, and `tofu`, which applies your OpenTofu code to the virtual cluster. With `--cluster`, `virga init` also loads `linstor` and `ovn` if the cluster uses them. To load a module yourself, import it in `virga/main.go` and add it to `Modules`:

```go
import "hosaka.cc/virga/linstor"

Modules: []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}},
```

Then run `go mod tidy` in `virga/`. Without it the build fails with `missing go.sum entry`:

```bash
cd virga
go mod tidy
```

`tofu` also needs to know which files of your code differ on a virtual cluster. `examples/cluster-basic` shows how, and the other directories in `examples/` do the same for `linstor` and `ovn`.

## Versions

`virga --version` prints the version of Virga that runs. In a repository with a `virga/` directory that is the one `virga/go.mod` pins, whichever `virga` is installed. To move it to the newest:

```bash
cd virga
go get hosaka.cc/virga@latest
go mod tidy
```

Until the first major version, a new minor version may change the interface your own modules are written against, so expect breaking changes until v1. Where breaking changes are inevitable the release notes will mention the details and provide a migration path.

## AI Use

> | How | Why |
> | :--- | :--- |
> | ![AI:W](https://github.com/jdonszelmann/0rwx.com/blob/main/static/50x50/AI-W-50x50.png?raw=true) | [AI:W](http://0rwx.com) **Virga is written with LLM assistance using [superpowers](https://github.com/obra/superpowers). I read the code when necessary, never merge changes I didn't test, make sure the documentation is well written, and steer the agent.** |

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) has more details on how to get started and what happens to a pull request once it is open.

## Mirrors
This repository is hosted on [Forgejo](https://code.hosaka.cc/hosaka/virga) which mirrors to the following git forges:
- [<img src="https://raw.githubusercontent.com/humanetech-community/awesome-humane-tech/main/logo/codeberg.svg?sanitize=true" width="16"/>](https://codeberg.org/hosaka/virga) - https://codeberg.org/hosaka/virga
- [<img src="https://raw.githubusercontent.com/humanetech-community/awesome-humane-tech/main/logo/github.svg?sanitize=true" width="16"/>](https://github.com/hosaka/virga) - https://github.com/hosaka/virga

