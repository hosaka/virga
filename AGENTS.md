# Legal

 - All contributions to this repository must be compatible with the Apache 2.0 license.
 - Specifically (but not limited to), contributions cannot include code licensed under the terms of the GPL, AGPL or LGPL licenses.

# Docs and Notes

- Go easy on the semicolons, they are ugly as fuck. Use a comma or a full stop instead to break up parts of a sentence.

# Specs and plans

 - `docs/SPEC.md` is the overview of what Virga is. It changes only when Virga gains a large feature or its architecture changes.
 - `docs/SPEC.md` refers only to other files under `docs/*.md`. It has no link to `docs/superpowers/` and doesn't name it.
 - A design for a change is a dated file in `docs/superpowers/specs/`, and its plan goes in `docs/superpowers/plans/`, the superpowers defaults.
 - A new design names the earlier designs it changes.
 - A design isn't edited once its change is built, apart from a link that broke. What changes later goes into a new design, which names the earlier one.
 - A design by subject, dated 2026-12-29, holds the state of one part of Virga on the day `docs/SPEC.md` was split.
 - A design of a phase is that phase's record, and `docs/ROADMAP.md` links to each.
 - The first design, `2026-12-18-virga-design.md`, is background only. Where it differs from a later design the later one is right.
 - A plan's `Spec:` names the design it implements.
 - `docs/ROADMAP.md` changes when a phase starts or is done.
 - `docs/UPSTREAM.md` gets a row when work finds a fact about upstream.
 - In `docs/TESTING.md` and `docs/UPSTREAM.md` a link to a design stays only where a reader can't follow the text without it.
 - `docs/*.md` is written with the `/simple-english` skill. What goes under `docs/superpowers/` is written as usual.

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
