# Contributing

Check the following guidelines before contributing to the project.

## License and copyright

By default, any contribution to this project is made under the Apache 2.0 license.

The author of a change remains the copyright holder of their code (no copyright assignment).

## Pull requests

Virga is built and tested on [Forgejo](https://code.hosaka.cc/hosaka/virga) and [GitHub](https://github.com/hosaka/virga) is a mirror of it and primarily used for Issues, Pull Requests and general discussions. So a PR you open on GitHub is handled slightly differently than usual:

1. **It is reviewed on GitHub** in the pull request itself.
2. **Your commits are copied to Forgejo** where CI checks are run. GitHub doesn't show the test results for now but they can still be viewed on Forgejo. Commits you push later are copied too.
3. **It is merged on Forgejo** with a merge commit, which keeps your commits as you made them. The mirror then brings `main` to GitHub, and the pull request shows as merged.

You may be asked to rebase when your branch conflicts with `main`.

You can run the system tests yourself before submitting a PR (although it is not necessary). These need a host with KVM and Incus installed. See `docs/TESTING.md` on how to get started with testing.

Every commit must pass `just check` and `just test` on its own, so the history stays bisectable. `just check` needs to run from a git clone, since its scripts list the files through git. Although a source archive, downloaded from `.zip` or `.tar.gz`, can also be built without requiring checks.

### Commit structure

Separate commits should be used for:

- Documentation (`docs: Update XYZ` for files in `docs/`)
- A module (`<module>: Add XYZ` for changes to one of Virga's modules, e.g. `linstor: Check replica sync`)
- An engine package (`<package>: Change XYZ`, e.g. `substrate: Restore snapshots by layer key`)
- CLI (`cmd/virga: Add XYZ` for changes to `cmd/virga/`)
- Tests (`tests: Add test for XYZ` for scenarios and system tests)
- Examples (`examples: Add XYZ` for an example's HCL and adapter under `examples/`)
- Dependencies (`go.mod: Update XYZ` for `go.mod` and `go.sum`, nothing else)
- Tools (`tools: Change XYZ` for `mise.toml`, `justfile` and its modules, `prek.toml`, `.golangci.yml`, `.goreleaser.yml` and `test/lint/`)
- CI (`ci: Change XYZ` for anything related to CI changes)

The prefix is the package path, and a change that spans packages is split into a commit per package where it can be. Generated files never go in the commit that changes the code.
