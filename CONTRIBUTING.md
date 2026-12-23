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
- Tools (`tools: Change XYZ` for `mise.toml`, `justfile`, `prek.toml`, `.golangci.yml` and `test/lint/`)
- CI (`ci: Change XYZ` for anything related to CI changes)

The prefix is the package path, and a change that spans packages is split into a commit per package where it can be. Generated files never go in the commit that changes the code.

Every commit passes `just check` and `just test` on its own, so the history stays bisectable.
