# Pull requests and releases

Issues are on GitHub, and so are the pull requests. `#<n>` is therefore a number on GitHub and `!<n>` is a pull request on Forgejo. A commit that says `Fixes #<n>` closes the issue when the mirror brings it to GitHub.

## Taking in a pull request from GitHub

```bash
just pr create <n>
```

`<n>` is the number on GitHub. The recipe pushes the commits to Forgejo as the branch `github-<n>` and opens a pull request there with the same title and a link back.

- **CI runs for the pull request on Forgejo**. A pushed branch alone starts nothing.
- **The commits stay as they are**. GitHub marks a pull request as merged when the same commits arrive in `main`, so don't rebase or amend them.
- **The merge gets a GitHub number.** Forgejo suggests the title `<title> (!<m>)`. Change the end to `(#<n>)`, so the history and the release notes name the pull request on GitHub.
- **Newer commits** are taken in with `just pr update <n>`.

## Releases

A pushed tag `v*` starts the Release workflow. It builds the binaries, publishes them on Forgejo and copies the release to GitHub and Codeberg.

Tag a commit on `main` that the Checks and the System tests workflows passed on. A commit that changed only docs started no System tests, so there the last run before it counts, or one started by hand on `main`. The Release workflow starts no system test, so nothing else checks this.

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
- **A run that failed for a reason outside the commit,** such as the network, is run again from the Actions page. When the Release job had already created the release, delete the release on Forgejo first and leave the tag.

### Copies on other mirrors

The `mirror-release.sh` script copies the release from Forgejo, with its title, notes and files. It needs a secret for each mirror it copies to:

| Secret | What it is |
|---|---|
| `GH_RELEASE_TOKEN` | a fine-grained GitHub token for `hosaka/virga` alone, with write access to its contents |
| `CODEBERG_RELEASE_TOKEN` | a Codeberg token with write access to repositories |

```bash
TOKEN=$(gh auth token) .forgejo/scripts/mirror-release.sh github v0.2.0
```
