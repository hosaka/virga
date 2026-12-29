# Phase 9f: releases

A stage between two phases that changes no operation. It is built beside phase 10a, and neither needs the other.

**Delivers:** a tag on `main` becomes a release on the forge with the `virga` binaries, and a repository with a `virga/` directory pins that version.

- **`just build`,** which builds the host's `virga` into `dist/`.
- **`goreleaser check`** as one of the scripts of `just check`.
- **The Release workflow,** [Virga's own tests](2026-12-29-own-tests-design.md), which a pushed `v*` tag starts, in a container on `linux-amd64`, since it needs no KVM. It runs `just check` and `just test`, fails unless a build of the tag prints the tag as its version, and then runs goreleaser. It starts no system test. goreleaser publishes with the token the forge makes for each job, which it gets as `GITEA_TOKEN` through `env:`, so the repository keeps no secret for it. `just check` fails on a secret in a `run:` line.
- **`virga --version`,** [Command line interface](2026-12-29-cli-design.md), which prints the version of Virga that runs, from its build info and nothing else.
- **How a release is made,** in `.forgejo/README.md`: the maintainer tags, signed, a commit on `main` whose Full run passed.
- **How a release is installed and what a version means,** in [Build](2026-12-29-toolchain-design.md#build), [Layers and the cache](2026-12-29-layers-design.md), [The adapter](2026-12-29-adapter-design.md) and [Command line interface](2026-12-29-cli-design.md), the README and AGENTS.md.

**Proven by:** the releases `v0.1.0-rc.1` and `v0.1.0`, both on `7bf3fa4`, whose Full run passed too.
- `goreleaser release --snapshot --clean` builds the four binaries on the workstation. The one for Linux on x86_64 has the main module's version and a sum for each of its 76 dependencies.
- Two such builds of one commit in different directories have equal checksums. So has a build of `v0.1.0-rc.1` on the workstation and the release the runner made of it.
- The Release workflow took 2 minutes 18 seconds for the candidate. The forge shows it as a pre-release with the four binaries and their checksums, which match, and 15 merged pull requests as its notes. `v0.1.0`, the second tag on the commit, came out as `v0.1.0` and as no pre-release, with the same 15.
- On a machine with no checkout the downloaded candidate prints `v0.1.0-rc.1`. `virga init` in an empty repository writes a `go.mod` that asks for that tag, and `virga test` passed `TestClusterForms` on release 202612240411.
- `go install` of the candidate in a container with an empty module cache gives a `virga` that prints the tag.
- The README's `latest` link answered 404 while there was only the candidate. It serves `v0.1.0` since.
- The fetch of `virga init` works from an empty module cache with Go's default proxy, in 24 seconds, and with `GOPROXY=direct`, in 75. Both ask Go's checksum database and write the same `go.sum`.
- A repository moves its pin from the candidate to `v0.1.0` with `go get`, and `virga --version` prints `v0.1.0` there while the installed candidate prints its own version elsewhere. Right after the tag Go's proxy still answered `@latest` with the candidate, and `go get` of the version by name worked at once.
- A released binary's layer keys, [Layers and the cache](2026-12-29-layers-design.md), on their first real run. The candidate built `installed` in 195 seconds and restored it in 1. `v0.1.0` refused that snapshot as stale, `module hosaka.cc/virga@v0.1.0 is new, module hosaka.cc/virga@v0.1.0-rc.1 is gone`, built its own in 133 seconds and restored it.
- The macOS binaries are built and not run, [Still not checked on real hardware](../../ROADMAP.md#still-not-checked-on-real-hardware).

It runs no area of `just system`. The change to `cli` prints a version and changes no operation, no test reads the Release workflow, and the Full run after the merge runs the whole suite.

**Settles:**
- **A clean build of a commit without a tag counts as released,** [Layers and the cache](2026-12-29-layers-design.md). Go gives it a version that names the commit, which says what its code is as exactly as a tag does. `virga init` from such a build works once the commit is on the forge.
- **The versions are `v0.<n>.<p>`** for as long as the module interface may change, [The adapter](2026-12-29-adapter-design.md). Each merged phase gets the next `n` and a fix between two phases the next `p`.
- **Releases are plain tags.** `v0.1.0-rc.1` is the one candidate and proves the workflow for `v0.1.0`. Another comes only when the Release workflow itself changes.
- **A tag is never moved or used again,** since Go's proxy and checksum database keep what they have seen. A release that went wrong gets a new version.
- **A release's notes have a line for each pull request merged since the release before it,** with its title.
