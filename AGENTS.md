# Legal

 - All contributions to this repository must be compatible with the Apache 2.0 license.
 - Specifically (but not limited to), contributions cannot include code licensed under the terms of the GPL, AGPL or LGPL licenses.

# Docs and Notes

- Go easy on the semicolons, they are ugly as fuck. Use a comma or a full stop instead to break up parts of a sentence.

# Specs and plans

 - `docs/SPEC.md` is the single specification for what Virga does and `docs/DESIGN.md` is the design it grew from, background only.
 - Design work that changes what SPEC.md says updates SPEC.md, it doesn't start a separate design doc.
 - Design docs for a single feature go in `docs/superpowers/specs/` and plans in `docs/superpowers/plans/`, the superpowers defaults.
 - A plan's `Spec:` names the SPEC.md section it implements.

# Formatting

 - `just check` enforces the formatting, linters and every style rule a tool can check. Run it before calling work done.
 - `just fmt` fixes the formatting `just check` reports, prefer it to manual editing when fixing check issues.
 - Code comments should be no longer than one line, unless they are required to cover complex unintuitive logic.
 - A comment is **not** a fix for these cases - fix the code instead:
   - The definition name diverges from what the code actually does → rename it.
   - Simple logic is written in a needlessly complex way → simplify it.
   - Comment is growing into a list. "when X, unless Y, otherwise Z" → split the code, do not duplicate what is already written in code.
 - Do not write comments in code that explain what it "used to do" when changing functionality, comments are not a history log. Only describe the current situation.
 - Commit messages should similarly be kept as short and to the point as possible, no need to summarize the whole issue.

# Releases

 - Only the user makes a release. Never create, move, delete or push a tag.
 - A build takes its version from the tag through Go's build info. Never write a version into a file or a linker flag.
 - `.forgejo/README.md` says how a release is made and `README.md` how one is installed.

# Testing / validation

 - `docs/TESTING.md` says how tests are run and written. Read it before running or writing one.
 - The commit structure described in `CONTRIBUTING.md` should generally be followed.
 - Name the remote in every incus command, `virga:` for test machines. The client's default remote may be a production cluster.
 - Never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. Real output stays out of the repo.

 # External references

If you need to lookup anything related to Incus/IncusOS inner workings you can use these repos:
- `https://github.com/lxc/incus` - Incus itself, server/client and APIs.
- `https://github.com/lxc/incus-os` - IncusOS that runs on cluster nodes.
- `https://github.com/lxc/terraform-provider-incus` - Provider used to manage the Incus.
- `https://github.com/FuturFusion/operations-center` - Operations Center, a separate service that registers IncusOS servers, builds pre-seeded install images, creates clusters and rolls out updates. Prior art for these operations, rather than a dependency or a source of truth about IncusOS.
