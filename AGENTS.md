# Legal

 - All contributions to this repository must be compatible with the Apache 2.0 license.
 - Specifically (but not limited to), contributions cannot include code licensed under the terms of the GPL, AGPL or LGPL licenses.

# Docs and Notes

- Go easy on the semicolons, they are ugly as fuck. Use a comma or a full stop instead to break up parts of a sentence.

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

# Testing / validation

 - The commit structure described in `CONTRIBUTING.md` should generally be followed.
 - All branches are expected to pass `just check` and `just test`.
 - Excessive unit tests are generally discouraged.
 - When possible, existing system tests should be extended to cover new features.
 - A full local system test run isn't required prior to contribution, all tests get run in our CI.

 # External references

If you need to lookup anything related to Incus/IncusOS inner workings you can use these repos:
- `https://github.com/lxc/incus` - Incus itself, server/client and APIs
- `https://github.com/lxc/incus-os` - Incus OS that runs on cluster nodes
- `https://github.com/lxc/terraform-provider-incus` - Provider used to manage the Incus

