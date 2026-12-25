# Contributing

Check the following guidelines before contributing to the project.

## License and copyright

By default, any contribution to this project is made under the Apache 2.0 license.

The author of a change remains the copyright holder of their code (no copyright assignment).

## Pull requests

### Commit structure

Separate commits should be used for:

- Documentation (`docs: Update XYZ` for files in `docs/`)
- A module (`<module>: Add XYZ` for changes to one of Virga's modules, e.g. `linstor: Check replica sync`)
- An engine package (`<package>: Change XYZ`, e.g. `substrate: Restore snapshots by layer key`)
- CLI (`cmd/virga: Add XYZ` for changes to `cmd/virga/`)
- Tests (`tests: Add test for XYZ` for scenarios and system tests)
- Examples (`examples: Add XYZ` for an example's HCL and adapter under `examples/`)
- Dependencies (`go.mod: Update XYZ` for `go.mod` and `go.sum`, nothing else)
- Tools (`tools: Change XYZ` for `mise.toml`, `justfile`, `prek.toml`, `.golangci.yml`, `.goreleaser.yml` and `test/lint/`)
- CI (`ci: Change XYZ` for anything related to CI changes)

The prefix is the package path, and a change that spans packages is split into a commit per package where it can be. Generated files never go in the commit that changes the code.

Every commit passes `just check` and `just test` on its own, so the history stays bisectable. `just check` needs a git clone, since its scripts list the files through git. A source archive can be built and not linted.

## Releases

A pushed tag `v*` starts the Release workflow, which builds the binaries and publishes them on the forge. Only the maintainer tags.

Tag a commit on `main` that the Tests and the Full run workflows passed on. A commit that changed only docs started no Full run, so there the last one before it counts, or a Test release run of `main`. The Release workflow starts no system test, so nothing else checks this.

Name that commit when you tag, since `main` may have moved on, and run `just check` on it right before. A finding that is new that day, such as one of govulncheck's, stops the workflow after the tag is spent:

```bash
git fetch origin
git switch --detach <commit>
just check && git tag -s v0.2.0 -m v0.2.0 <commit>
git push origin v0.2.0
```

- **The version** is the next `v0.<n>.0` for a merged phase and `v0.<n>.<p>` for a fix between two.
- **A release is a plain tag with no candidate before it.** Only a change to the Release workflow itself gets one first, `v0.<n>.0-rc.1`. The release is then tagged on the same commit as the candidate that passed.
- **A tag is never moved, deleted or used again,** because Go's proxy and checksum database keep what they have seen. When something is wrong with the commit, its workflow file included, the fix gets a new version. A version nobody should use is named by a `retract` line in the next one's `go.mod`.
- **A run that failed for a reason outside the commit,** such as the network, is run again from the Actions page. When it had already created the release, delete the release on the forge first and leave the tag.
