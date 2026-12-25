# Phase 9f: Releases, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A signed tag on `main` becomes a release on the forge with the `virga` binaries, and a repository with a `virga/` directory pins that version.

**Architecture:** Go stamps the version into every build from git, so the tag is the only thing a release sets. A workflow that a `v*` tag starts runs the checks and the unit tests, compares the build's version with the tag and hands over to goreleaser. `virga --version` prints what the build info says, and `virga init` asks for the same.

**Tech Stack:** Go 1.26.12, goreleaser 2.20.6, just 1.59, Forgejo Actions on Forgejo 17. Nothing new.

**Spec:** `docs/SPEC.md` section 14 "Phase 9f", and sections 4.2, 5.7, 7.1, 9, 10.2, 11.2 as Tasks 1 to 4 leave them. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- This plan and section 14's entry are on the branch `planning-releases`. Tasks 1 to 5 are on `releases`, which starts from it. Task 8 is a branch and pull request of its own. Nothing is committed on `main`.
- **Only the user creates and pushes a tag, a forge secret or a forge setting.** An agent tags nothing in this checkout. Tags for a trial go in a clone under the scratchpad, whose `origin` is a local path.
- **Before `v0.1.0-rc.1` is on the forge, nothing asks Go's proxy or checksum database for `hosaka.cc/virga`.** They keep what they see, and an answer that a version is missing is cached too. A trial that has to fetch Virga sets `GOPRIVATE=hosaka.cc`.
- **Phase 10a is being built in `.claude/worktrees/phase-10a`** on `power-start-and-resume`. Don't touch it. Both branches change `docs/SPEC.md` sections 11 and 14, and no other file of this plan is in its plan. Whichever merges second rebases.
- **No area of `just system` runs.** Only Task 7 starts environments. Tell the user before each of its two proofs and wait for the answer.
- The version has one source, `debug.ReadBuildInfo`. No `-X`, no version in a file.
- `CGO_ENABLED=0` for `just build`, as for a release.
- Nothing runs against a real cluster. Name the remote in every incus command, `virga:`.
- Each commit passes `just check` and `just test` and follows `CONTRIBUTING.md`, with SPEC.md changes in a `docs:` commit of their own. Run `just fmt` first. Comments are one line. No semicolons in the docs.
- Links go to `code.hosaka.cc`, never to `git.hosaka.cc`.
- Out of scope: signing the binaries, any system test started by the Release workflow.

## What the forge needs

The repository's Releases unit, which was off and is on now. Nothing else, there is no secret to add, decision 6.

## Decisions this plan makes

The facts were tried in a scratch clone with the pinned tools, without publishing anything.

1. **The phase is 9f,** a stage like 9c to 9e, so 10a and everything after it keep their numbers.
2. **`virga --version`, on `virga` alone, and no `virga version`.** Every Incus binary has `--version`, which prints the bare number. `incus version` exists to print a server's version beside the client's, and Virga has no server. Incus takes the flag on every subcommand and ignores it there, so `incus list --version` lists. Here `virga cluster poweroff --version` would then power off, so any subcommand refuses the flag with exit code 2. Cobra would add `-v` by itself, and Incus has none, so the flag is declared by hand.
3. **It prints the version of Virga that runs.** In a repository with `virga/` that is what `virga/go.mod` pins, since the launcher has built it. Outside one it is the installed binary's. A Virga replaced by a checkout is `(devel)`.
4. **A clean build of a commit without a tag counts as released.** `v0.0.0-20261225135655-b624e8c99e6f` names its code exactly, so its layer keys are right, and `released` in `layer/code.go` stays as it is. `virga init` from one worked against the forge. With a commit that wasn't pushed, `go mod tidy` fails with `invalid version: unknown revision 001ab3579eb9`, `virga/` is removed and the exit code is 1, which is enough for the few who build Virga themselves.
5. **`ldflags` are `-s -w`.** goreleaser's default also records `main.version` and the time of the build in the build info, where `go version -m` shows a second version. Without the time, and with `-trimpath`, two builds of one commit are identical whatever the directory.
6. **The job's own token publishes the release,** `secrets.FORGEJO_TOKEN`, which goreleaser gets as `GITEA_TOKEN`. The forge makes one for every job, for this repository alone, with write permission unless the job is of a pull request from a fork. Read in the docs and the source of Forgejo 17.0.1: `RepoAccess` in `routers/api/v1/permissions/repo_access.go` gives it write access to every unit, releases among them, and the push permission that goreleaser asks for before it builds. The candidate is the first run that shows it.
   - **`force_token: gitea` goes with it.** The same token is in every step's environment as `GITHUB_TOKEN`, and goreleaser fails with `multiple tokens found, but only one is allowed` when it has `GITEA_TOKEN` too.
7. **`prerelease: auto`.** Without it the forge would show `v0.1.0-rc.1` as a full release.
8. **`GORELEASER_CURRENT_TAG` is the tag that was pushed.** With a candidate and its release on one commit goreleaser takes the candidate and Go stamps the release, so the default would have published binaries of `v0.1.0` as `v0.1.0-rc.1` again.
9. **The job compares the build's version with the tag before goreleaser runs.** It catches a candidate's job run again after its release was tagged on the same commit, which would publish the release's binaries as the candidate's, and a published version can't be taken back. goreleaser itself refuses a tree with changes and a commit without the tag. The step says so earlier and more plainly.
10. **The notes are the titles of the merged pull requests,** goreleaser's own list with a filter on `^Merge pull request `. Unfiltered, the first release lists all 712 commits, filtered 14 pull requests. `git.ignore_tags` passes over the candidates, since after a failed `rc.1` the notes of `v0.1.0` would otherwise start at it. The other choice is `changelog: disable: true`, no notes at all.
11. **One candidate, for the first release only.** `v0.1.0-rc.1` proves the pipeline, then comes `v0.1.0`, on the same commit, so the code is what was proven and the notes cover everything before it. After that releases are plain tags. A candidate comes back only when the Release workflow itself changes.
12. **`just check` fails on a secret in a `run:` line,** one word more in `workflow-inputs.sh`, which today passes over it, as arbitre does.
13. **A published file is never replaced.** `replace_existing_artifacts` stays off, so a job that is run again after some files were uploaded fails until the user has deleted the release on the forge. The tag stays.

## Review Focus

- **`virga --version` in a repository that pins an older release** says the pinned one. `TestVersionOfABuild`, Task 1.
- **`virga cluster poweroff --version`** runs nothing. `TestVersionFlag`, Task 1.
- **A candidate and its release on one commit:** the job for each publishes its own tag, or stops. The trial in Task 3.
- **A tree that a test left dirty** stops the job before anything is published. The trial in Task 3.
- **A token written into a `run:` line** fails `just check`. Task 2.

## Files

| File | For |
|---|---|
| `cli/adapter.go`, `cli/cli.go`, `cli/export_test.go`, `cli/adapter_test.go` | the version and its flag |
| `layer/code_test.go` | a build of an untagged commit counts as released |
| `justfile`, `.goreleaser.yml`, `test/lint/goreleaser.sh`, `test/lint/workflow-inputs.sh` | the build, the config and their checks |
| `.forgejo/workflows/release.yml` | the workflow |
| `CONTRIBUTING.md`, `README.md`, `AGENTS.md`, `docs/SPEC.md` | the words |

---

### Task 1: `virga --version`

**Files:**
- Modify: `cli/adapter.go` (`version`, `initDir`), `cli/cli.go` (`root`), `cli/export_test.go`
- Test: `cli/adapter_test.go`, `layer/code_test.go`

**Interfaces:**
- Produces: `virga --version`, which prints the version and a newline on stdout and exits 0. In `cli`:

```go
// versionOf is the version of Virga in the build info, its replacement's when it is replaced, "(devel)" when it has none.
func versionOf(info *debug.BuildInfo) string
```

- [ ] **Step 1: Write the failing tests.** `export_test.go` gets `var VersionOf = versionOf`.

`TestVersionOfABuild`, on `cli.VersionOf`:

| Build info | Want |
|---|---|
| main `hosaka.cc/virga` at `v0.1.0` | `v0.1.0` |
| main `lab/virga` at `(devel)`, dependency `hosaka.cc/virga` at `v0.1.0` | `v0.1.0` |
| the same, the dependency at `v0.0.0` with `Replace` `../..` at `(devel)` | `(devel)` |
| empty | `(devel)` |

```go
func TestVersionFlag(t *testing.T) {
	cli.SetVersion(t, "v0.1.0-rc.1")

	code, stdout, stderr := virga(t, "--version")
	if code != 0 || stdout != "v0.1.0-rc.1\n" || stderr != "" {
		t.Errorf("--version = %d, %q, %q, want 0 and the version alone", code, stdout, stderr)
	}

	for _, args := range [][]string{{"-v"}, {"version"}, {"cluster", "poweroff", "--version"}} {
		code, stdout, stderr = virga(t, args...)
		if code != 2 || stdout != "" {
			t.Errorf("%v = %d, %q, %q, want a usage error", args, code, stdout, stderr)
		}
	}
}
```

- [ ] **Step 2:** `go test ./cli -run TestVersion`. Expected: FAIL, `versionOf` undefined.
- [ ] **Step 3: Implement.** `versionOf` looks for the path `adapter.Own` in `info.Main`, then in `info.Deps`. `version` calls it, and is `(devel)` without build info, so `initDir` no longer asks for `""`. `root` sets `root.Version`, the version template `{{.Version}}\n` and a flag of its own on `root.Flags()`, not on the persistent ones: `version`, `print the version of Virga that runs`.
- [ ] **Step 4:** `go test ./cli`. Expected: PASS, `TestInitNeedsAVersion` among them.
- [ ] **Step 5: Pin decision 4.** `TestCodeOfAReleasedBinary` in `layer/code_test.go` runs for the versions `v1.2.3` and `v0.0.0-20261225135655-b624e8c99e6f`. `go test ./layer -run TestCodeOfAReleasedBinary`. Expected: PASS without a change to `layer/code.go`.
- [ ] **Step 6: Commit** `cli: Print the version with --version`, then `layer: Test the code of a build of an untagged commit`.
- [ ] **Step 7: SPEC.md.** Commit `docs: Say what virga --version prints`.
  - Section 9, "Flags", a row: `--version`, on `virga` alone, prints the version of Virga that runs, section 7.1.
  - Section 9, "Where Virga differs from the Incus CLI": decision 2's reason why no subcommand takes it.
  - Section 7.1, "The launcher", at "The Virga library inside": decision 3.
  - Section 5.7, at "A released binary", and section 9 at "`go.mod` asks for the version": decision 4.

### Task 2: The build and its checks

**Files:**
- Create: `test/lint/goreleaser.sh`, mode 0755
- Modify: `justfile`, `.goreleaser.yml`, `test/lint/workflow-inputs.sh`

**Interfaces:**
- Produces: `just build`, which leaves `dist/virga`. goreleaser's config, which Task 3 runs.

- [ ] **Step 1: The recipe,** after `check` and `fmt`:

```just
[doc("build the host's virga into dist/")]
build: (onpath 'go')
    CGO_ENABLED=0 go build -o dist/ ./cmd/virga
```

- [ ] **Step 2:** `just build && dist/virga --version`. Expected: a pseudo-version of the last commit, with `+dirty` while the tree has changes.
- [ ] **Step 3: The config.** Add to `.goreleaser.yml` what decisions 5, 6, 7 and 10 say, the rest stays:

```yaml
# A job has GITHUB_TOKEN too, and goreleaser takes only one
force_token: gitea

git:
  # The notes go back to the last release, not to a candidate
  ignore_tags:
    - "*-rc.*"

builds:
  - id: virga
    # The same bytes whatever the directory
    flags:
      - -trimpath
    # Without goreleaser's own version and date, since the build info has the version
    ldflags:
      - -s -w

release:
  prerelease: auto

changelog:
  filters:
    include:
      - "^Merge pull request "
```

- [ ] **Step 4: `test/lint/goreleaser.sh`** in the style of `golangci.sh`: an `echo "Checking the goreleaser configuration..."`, then `goreleaser check`. Where `git remote` prints nothing it says that it skips the check for that reason and exits 0, since goreleaser fails there with any configuration. `check` in the `justfile` asks for `(onpath 'goreleaser')` too. Run it, then once with `prerelease: auto` misspelled as `prereleas`. Expected: exit 0, then a failure that names the field.
- [ ] **Step 5: The secret.** In `workflow-inputs.sh` the pattern `(inputs|vars)` becomes `(inputs|vars|secrets|(github|forgejo)\.token)`, since the job's token has both names, and its first `echo` says `no workflow input, variable or secret`. Try it on a temporary `.forgejo/workflows/bad.yml` with `run: GITEA_TOKEN=${{ secrets.FORGEJO_TOKEN }} goreleaser release`. Expected: an `ERROR:` line that names the file, and none once the file is gone.
- [ ] **Step 6: Commit** `tools: Add just build and check the goreleaser configuration`, then `tools: Refuse a secret in a workflow's run line`.
- [ ] **Step 7: The snapshot,** on the clean commit: `goreleaser release --snapshot --clean`. Expected: `dist/` has `virga_linux_amd64_v1`, `virga_linux_arm64_v8.0`, `virga_darwin_amd64_v1` and `virga_darwin_arm64_v8.0`, and `checksums.txt` has four lines, `bin.linux.virga.x86_64`, `bin.linux.virga.aarch64`, `bin.macos.virga.x86_64` and `bin.macos.virga.aarch64`. Then:

```bash
go version -m dist/virga_linux_amd64_v1/virga | awk '$1=="mod"{print $3} $1=="dep"{n++; if ($4=="") m++} END{print n " dependencies, " m+0 " without a sum"}'
```

Expected: the commit's pseudo-version and `0 without a sum`. Keep the output for Task 8.

### Task 3: The Release workflow

**Files:**
- Create: `.forgejo/workflows/release.yml`

**Interfaces:**
- Consumes: `just build`, `dist/virga --version`, `.goreleaser.yml`.

- [ ] **Step 1: Write the workflow.** The image, the actions and their pins are those of `tests.yml` at that moment.

```yaml
name: Release

on:
  push:
    tags:
      - 'v*'

concurrency:
  group: release
  cancel-in-progress: false

jobs:
  release:
    name: Release
    runs-on: linux-amd64
    timeout-minutes: 45
    container:
      # The actions need Node, mise installs everything else
      image: docker.io/library/node:24-bookworm@sha256:cc20f01f0ea153efb1ec65804424f45637920784bba93874171d228c386fcb5f
    env:
      # goreleaser would pick one itself when a commit has two tags
      GORELEASER_CURRENT_TAG: ${{ github.ref_name }}

    steps:
      - name: Checkout
        uses: https://code.forgejo.org/actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          # Go takes the version from the tags and goreleaser the notes from the history
          fetch-depth: 0

      - name: Install tools
        uses: https://github.com/jdx/mise-action@7e2b3c3d1450331892809a84e22e30e3f52c1e92 # v5.5.0
        env:
          MISE_GITHUB_TOKEN: ${{ secrets.MISE_TOKEN }}

      - name: Download Go dependencies
        run: go mod download

      - name: Run static analysis
        run: just check

      - name: Unit tests
        run: just test

      - name: Compare the version with the tag
        run: |
          just build
          built=$(dist/virga --version)
          if [ "$built" != "$GORELEASER_CURRENT_TAG" ]; then
            echo "the build says $built and the tag is $GORELEASER_CURRENT_TAG" >&2
            exit 1
          fi

      - name: Release
        run: goreleaser release --clean
        env:
          GITEA_TOKEN: ${{ secrets.FORGEJO_TOKEN }}
```

- [ ] **Step 2: Lint it.** `arbitre -c .forgejo/arbitre.yaml .forgejo/workflows/release.yml` and `test/lint/workflow-inputs.sh`. Expected: both exit 0.
- [ ] **Step 3: Commit** `ci: Release a version tag`.
- [ ] **Step 4: Try its last two steps in a clone** under the scratchpad, made with `git clone` of this branch. For the last one use `GITHUB_TOKEN=x GITEA_TOKEN=x goreleaser release --clean --skip=publish`, which publishes nothing.

| In the clone | Expected |
|---|---|
| tag `v0.1.0-rc.1`, and the variable at it | the versions agree, goreleaser logs `current=v0.1.0-rc.1`, and `dist/CHANGELOG.md` lists merged pull requests alone |
| tag `v0.1.0` on the same commit too, the variable at it | they agree, `current=v0.1.0`, and `go version -m` on a binary says `v0.1.0` |
| the variable back at `v0.1.0-rc.1` | `the build says v0.1.0 and the tag is v0.1.0-rc.1`, exit 1 |
| an untracked file in the tree, the variable at `v0.1.0` | `the build says v0.1.0+dirty`, exit 1 |

- [ ] **Step 5: SPEC.md 10.2,** "In CI". Commit `docs: Describe the Release workflow`.
  - A row in the table of workflows: Release, started by a pushed tag `v*`, runs no system test but `just check`, `just test` and the release, section 4.2.
  - The sentence before the table keeps its three workflows, which share the recipe and the action. Release shares neither, nor their concurrency group.
  - A bullet with what Step 1 compares and why, decision 9.

### Task 4: How a release is made and installed

**Files:**
- Modify: `CONTRIBUTING.md`, `README.md`, `AGENTS.md`, `docs/SPEC.md` sections 4.2 and 11.2

- [ ] **Step 1: CONTRIBUTING.md.** `.goreleaser.yml` joins the files of the `tools:` prefix. A new section "Releases" says:
  - The maintainer makes a release by tagging a commit on `main` whose Full run passed. A commit that changed only docs started none, so there the last Full run before it counts, or a Test release run of `main`. The Release workflow starts no system test, so this is the only check that they passed.
  - The commands, with the tag signed:

    ```bash
    git fetch origin
    git switch --detach <commit>
    just check && git tag -s v0.2.0 -m v0.2.0 <commit>
    git push origin v0.2.0
    ```
  - The scheme, SPEC.md section 14 "Phase 9f": the next `v0.<n>.0` for a merged phase, `v0.<n>.<p>` for a fix between two.
  - In one line: a release is a plain tag with no candidate before it, and only a change to the Release workflow itself gets one first, `v0.<n>.0-rc.1`.
  - A tag is never moved, deleted or used again, because Go's proxy and checksum database keep what they have seen. Anything wrong with the commit, its workflow file included, gets a new version. A version nobody should use is named by a `retract` line in the next one's `go.mod`.
  - A job that failed for a reason outside the commit, such as the network, is run again from the Actions page. When it had created the release already, delete the release on the forge first and leave the tag.
- [ ] **Step 2: README.md,** with no version number anywhere. A section "Install" and one "Versions":
  - `go install hosaka.cc/virga/cmd/virga@latest` first, with a line that Virga needs the Go toolchain anyway and where go puts the binary.
  - For a machine without Go the newest release's file, from `https://code.hosaka.cc/hosaka/virga/releases/download/latest/<file>` to `~/.local/bin/virga`, and the `chmod`. A table of the four names by system. The checksum check after them, optional, with the `latest` link of `checksums.txt`.
  - `virga --version` says what runs. In a repository with a `virga/` directory that is the version its `go.mod` pins, and `go get hosaka.cc/virga@latest && go mod tidy` in `virga/` moves it.
  - Until the first major version a new minor version may change the module interface.
- [ ] **Step 3: AGENTS.md.** A section "Releases" of three lines: only the user tags, and an agent creates, moves or pushes no tag. A version comes from the tag through the build info and is written in no file. CONTRIBUTING.md has how a release is made, the README how one is installed.
- [ ] **Step 4: SPEC.md 4.2,** the bullet "Releases" in full: the Release workflow builds them on a `v*` tag for Linux and macOS on x86_64 and aarch64, statically linked, as raw binaries with `checksums.txt`. The version is Go's stamp from git, a tag's own, a commit's pseudo-version, or either with `+dirty`. The scheme and that a tag is final. `just build` builds the host's into `dist/`. In the bullet on the tools, `goreleaser check`, and `an input, a variable or a secret` where it says `an input or a variable`.
- [ ] **Step 5: SPEC.md 11.2,** a bullet: **The macOS binaries.** Every release has them, `just check` builds and vets the code, and none has been run.
- [ ] **Step 6:** `just check`. **Commit** `docs: Say how a release is made and installed`.

### Task 5: The pull request

- [ ] **Step 1:** `just check` and `just test` on the branch's last commit, side by side, then Task 2's Step 7 again.
- [ ] **Step 2:** superpowers:finishing-a-development-branch. The title is for a user, for one `Release Virga's binaries from a version tag`. The description says that no area of `just system` ran, and why, which proofs passed, which wait for the tags, and that the README's `latest` link answers 404 until `v0.1.0`:

> No area of `just system` ran. By docs/TESTING.md a change to `cli` touches every area and one to `.forgejo/` touches `ci`, but printing the version changes no operation, no test reads the Release workflow, and the Full run after the merge runs the whole suite.

- [ ] **Step 3:** After the merge, wait for the Full run on `main`. Tell the user when it has passed, and the commit to tag as `v0.1.0-rc.1`. Then wait for the tag.

### Task 6: The candidate, `v0.1.0-rc.1`

The user tags. Nothing here starts an environment.

- [ ] **Step 1: The job.** It is green, and its log has `current=v0.1.0-rc.1`. When it failed, CONTRIBUTING.md's rule says whether it is run again or the next candidate is `v0.1.0-rc.2`, which then stands for `rc.1` below.
- [ ] **Step 2: The release,** before anything asks the proxy for it:

```bash
curl -fsS https://code.hosaka.cc/api/v1/repos/hosaka/virga/releases/tags/v0.1.0-rc.1 | jq '{tag_name, prerelease, draft, files: [.assets[].name]}'
```

Expected: `prerelease` true, `draft` false, the four binaries and `checksums.txt`. Download all five and run `sha256sum --check checksums.txt`. Expected: four times `OK`. Keep `bin.linux.virga.x86_64` for Task 7.

- [ ] **Step 3: A machine with no checkout,** a container with an empty module cache. Two of them side by side, one as it is and one with `-e GOPROXY=direct`, which fetches every dependency from its own host. That took a minute for an untagged commit:

```bash
podman run --rm -i docker.io/library/golang:1.27.5-trixie bash -eu <<'E'
base=https://code.hosaka.cc/hosaka/virga/releases/download/v0.1.0-rc.1
cd "$(mktemp -d)"
curl -fsSLO "$base/bin.linux.virga.x86_64"
curl -fsSLO "$base/checksums.txt"
sha256sum --check --ignore-missing checksums.txt
install -m 755 bin.linux.virga.x86_64 /usr/local/bin/virga
go env GOPROXY GOSUMDB
virga --version
mkdir /lab && cd /lab && git init -q
virga init --name lab
grep hosaka.cc/virga virga/go.mod
sha256sum virga/go.sum
E
```

Expected both times: `v0.1.0-rc.1`, `created virga/ with the topology lab`, `require hosaka.cc/virga v0.1.0-rc.1`, and the same sum of `go.sum`. `GOSUMDB` is `sum.golang.org` in both. Google's proxy has fetched an untagged commit from the forge already. The checksum database hasn't, and if it can't reach the forge, both runs fail on the checksum database's lookup, since `GOPROXY=direct` asks it too. Then stop and tell the user.

- [ ] **Step 4: `go install`,** in a third container, whose module cache is empty too:

```bash
podman run --rm docker.io/library/golang:1.27.5-trixie bash -euc 'go install hosaka.cc/virga/cmd/virga@v0.1.0-rc.1 && "$(go env GOPATH)/bin/virga" --version'
```

Expected: `v0.1.0-rc.1`.

### Task 7: The released binary on a cluster

Each proof takes one environment of three nodes, 12 GiB. While it exists, `TestCIClean` in another branch's run skips, so that run doesn't start from nothing, and a `clean` that is already going would delete it. Say so when asking. Both run in directories outside any checkout, with the shell's `VIRGA_POOL` and `VIRGA_SECUREBOOT`.

- [ ] **Step 1: Ask the user,** then wait: `virga test` with the candidate, about 7 minutes.
- [ ] **Step 2:** In a new directory with `GOMODCACHE` at another new one, with the candidate from Task 6 as `virga`: `git init -q`, `virga init --name release-proof`, `virga test`. Expected: `TestClusterForms` passes and the exit code is 0. Then `virga env delete release-proof`.
- [ ] **Step 3: Tell the user** that the candidate has passed and that `v0.1.0` can be tagged on its commit, `git tag -s v0.1.0 -m v0.1.0 'v0.1.0-rc.1^{}'`. Wait for the tag, then do Task 6's Step 2 for `v0.1.0`. Expected: `prerelease` false, and `--version` says `v0.1.0`. Then the README's download and its checksum check as they are written, in a new `HOME`. Expected: `OK`, and `v0.1.0` where the candidate's binary says `v0.1.0-rc.1`.
- [ ] **Step 4: Ask the user,** then wait: the layer keys, about 6 minutes. `$rc` and `$new` are the two binaries, and the directory has no `virga/` above it.

| Command | Expected |
|---|---|
| `$rc env create release-keys --layer installed` | exit 0 |
| `$rc env snapshot list release-keys` | `empty` and `installed`, both current |
| `$rc env snapshot restore installed release-keys` | exit 0, `installed` restored |
| `$new env snapshot restore installed release-keys` | exit 2, stale, with `module hosaka.cc/virga@v0.1.0 is new` and `module hosaka.cc/virga@v0.1.0-rc.1 is gone` |
| `$new env rebuild installed release-keys` | exit 0. `empty` is stale too, so the environment is deleted and created again, and `installed` is built |
| `$new env snapshot list release-keys` | both current, with other keys than the candidate's |
| `$new env delete release-keys` | exit 0, and `incus project list virga:` has no `virga-release-keys` |

- [ ] **Step 5:** Anything that isn't as expected is a finding, superpowers:systematic-debugging. Its fix gets `v0.1.1`, never the same tag.

### Task 8: The record

- [ ] **Step 1:** A branch `releases-proof` from `main`. In SPEC.md:
  - Section 14 "Phase 9f", **Proven by**: each line with what Tasks 2, 6 and 7 showed, the sum of `go.sum` and the times among them, and the release's page.
  - Section 11: the phases built get 9f, and the table a row `a released binary: its version, virga init's fetch and its layer keys`.
- [ ] **Step 2:** A finding that stays open goes into the Delivers of a later phase, with its why and its test.
- [ ] **Step 3: Commit** `docs: Give phase 9f's runs`, then superpowers:finishing-a-development-branch.
