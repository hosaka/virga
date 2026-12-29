# Toolchain

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

## Dependencies

Virga builds on the packages Incus and IncusOS publish and on the libraries they already depend on. Versions are those of Incus's `main` in December 2026. Every dependency has to be compatible with the Apache 2.0 license, which `just check` enforces.

From Incus and IncusOS:

| Package | For Virga |
|---|---|
| `lxc/incus/v7/client`, `shared/api` | the host's and the cluster's Incus API: machines, snapshots, exec, files, storage, networks, operations |
| `shared/cliconfig` | the Incus client's remotes and certificates, for `--cluster` and the `virga` remote |
| `shared/cmd` | Incus's own table, CSV, JSON and YAML rendering |
| `shared/tls` | an environment's client certificate |
| `shared/units`, `shared/osarch`, `shared/termios` | sizes such as `4GiB`, architecture names, whether stdin is a terminal |
| `lxc/incus-os/incus-osd/api`, with `seed` and `images` | IncusOS's API types, the seeds and the release index. Pinned at the pseudo-version Incus's own `go.mod` pins, so the two agree. |

From the start:

| Module | For Virga |
|---|---|
| `spf13/cobra`, `spf13/pflag` | the CLI, behind the engine. Modules never import it. |
| `go.yaml.in/yaml/v4` | seeds and the topology |
| `golang.org/x/sync` | parallel installs where one failure cancels the others |
| `golang.org/x/sys` | the holder of an operation on macOS, read through `sysctl`, [Operations](2026-12-29-operations-design.md). BSD-3-Clause. |
| `smallstep/pkcs7` | the signature of a release index, [Releases](2026-12-29-incusos-releases-design.md). MIT. |
| `klauspost/pgzip` | decompressing release files, and compressing the probe's image |
| `kdomanski/iso9660` | the seed ISO. BSD-2-Clause. Neither upstream uses it. It writes plain ISO 9660 names, lower case with a `;1` version, and IncusOS reads them because Linux mounts the image without the version. Phase 1 installed every node from such an image. |
| `hashicorp/hcl/v2` with `hclwrite`, `zclconf/go-cty` | the seam's placement edits and environment files, [Working with your HCL](2026-12-29-seam-design.md). MPL-2.0 and MIT. |

When a module needs them:

| Module | For Virga |
|---|---|
| `LINBIT/golinstor` v0.66.0 | the linstor module. It is the client Incus's own LINSTOR driver uses. |
| `pkg/sftp` | the size of a DRBD device, read in a container. Incus's file pull can't read `/sys`. BSD-2-Clause, and Incus's client has it already. |
| `ovn-kubernetes/libovsdb` v0.9.1 | the ovn module, once reading the databases needs typed rows. Running `ovs-appctl` through exec comes first. |

## Build

- **The module** is `hosaka.cc/virga`, on the Go version `go.mod` names.
- **`cmd/virga`** is the launcher, [The adapter](2026-12-29-adapter-design.md). Where it finds no `virga/` directory it is Virga itself, with the modules incusos and cluster and the reference topology. A repository's adapter adds linstor and tofu, [linstor](2026-12-29-module-linstor-design.md) and [tofu](2026-12-29-module-tofu-design.md).
- **The tools** are pinned in `mise.toml`, tofu among them. `just check` runs the formatting, the linters and the license check, and cross-builds and vets for macOS, the system tests included. It fails on a govulncheck finding, and needs the network for govulncheck's database. It fails on a goreleaser configuration that isn't valid, and skips that check where git has no remote, since goreleaser needs one. It also fails on a workflow or an action that writes an input, a variable or a secret into a `run:` line: the value goes through `env:` and is read as a shell variable. The pre-commit hook runs `just check`, and lints the workflows and the action as well. A commit that changes only markdown gets the spelling check of its files alone, one that only deletes files gets neither, and the Tests workflow runs all of it either way. `just check` also checks the formatting of the examples' HCL and lints their modules. `just test unit`, or `just test` alone, runs the unit tests, one of them with the real tofu, and those of the examples' modules. Both need `tofu` on the path. `just test system` runs the system tests and `just test system <area>...` those of the areas named, [Virga's own tests](2026-12-29-own-tests-design.md), built with `CGO_ENABLED=0` so the probe can pack the test binary, [The harness](2026-12-29-harness-design.md). It stops a package at 60 minutes and hands what follows the areas to `go test` as separate words, so `just test system env install -run 'TestEnvCLI|TestInstallOneNode'` arrives as it is written. `just test example <name>` runs an example under `examples/` on a virtual cluster, and `just test example all` runs each of them, [Virga's own tests](2026-12-29-own-tests-design.md).
- **Releases** are made by a tag. The Release workflow, [Virga's own tests](2026-12-29-own-tests-design.md), runs on a pushed `v*` tag and has goreleaser build Virga for Linux and macOS on x86_64 and aarch64, statically linked. The forge's release has the four binaries as they are, with `checksums.txt`, and as its notes a line for each pull request merged since the release before it, `<title> (!<number>)`, or `<title> (#<number>)` for one that was opened on GitHub. That is the title of the merge commit, which `.forgejo/default_merge_message/MERGE_TEMPLATE.md` gives it, and the maintainer writes GitHub's number. A candidate counts as no release there. `just build` builds the host's own into `dist/`.
- **GitHub and Codeberg get a copy of each release,** with the same title, notes and files. The workflow's second job makes it from the release on Forgejo with `.forgejo/scripts/mirror-release.sh`, which checks the files against `checksums.txt`. In the notes, `!<number>` becomes a link to Forgejo. The script waits until the push mirror has brought the tag and never makes one. It skips a mirror it has no token for and leaves a release that is there already.
- **The release is built with `-trimpath`,** so two builds of one tag are the same bytes whatever the directory. Virga's own code reads no source path from the binary, and in its dependencies the flag changes only the file names they print: go-json looks for the name `<autogenerated>`, which stays as it is.
- **The version** is the one Go stamps into every build from git, and it is written nowhere else: the tag on its commit, or a version made of the commit where there is no tag, and either with `+dirty` when the tree has changes that weren't committed. It is `v0.<n>.<p>` while the module interface may change, [The adapter](2026-12-29-adapter-design.md). Each merged phase gets the next `n` and a fix between two phases the next `p`. A tag is final, since Go's proxy and checksum database keep what they have seen, so a release that went wrong gets a new version.
- **Installing one** is `go install hosaka.cc/virga/cmd/virga@latest`. A machine without Go downloads the newest release's file, which the forge serves under `/releases/download/latest/` and which is never a candidate's. The README has both. A repository pins its own in `virga/go.mod`, [The adapter](2026-12-29-adapter-design.md).

The build of a repository's `virga/` directory is in [The adapter](2026-12-29-adapter-design.md).
