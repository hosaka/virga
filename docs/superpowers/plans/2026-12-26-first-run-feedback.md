# First-run Feedback on v0.1.0, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga init && virga test` works on any supported host with nothing set, and what Virga prints helps someone who has read no manual.

**Architecture:** Virga finds `security.secureboot` itself when it creates an environment: it starts an empty machine for about 2 seconds and reads which UEFI variables the firmware wrote. The rest is wording, help output, the release notes and the commit hook, each a task of its own.

**Tech Stack:** Go 1.26.12, cobra 1.10.2, the Incus client 7.8.0, `fatih/color` 1.19.0 (in `go.mod` already, as indirect), goreleaser 2.20.6, prek 0.6.1.

**Spec:** `docs/SPEC.md` sections 4.2, 5.2, 7.1, 7.4, 8.1, 9, 10.1 and 15.2, each updated in the task that changes it. The feedback itself is the table below.

## Global Constraints

- Work on the branch `first-run-feedback`, from `main`. Nothing is committed on `main`, and only the user tags.
- `power-start-and-resume` in `.claude/worktrees/phase-10a` also changes `harness/harness.go`, `runtime/layers.go`, `docs/SPEC.md` and `docs/TESTING.md`, and merges after this. Don't touch that worktree, and keep away from the lines it changes. Before each commit to one of those files, `git merge-tree --write-tree HEAD power-start-and-resume` has to exit 0.
- Name the remote in every incus command, `virga:`, and close its stdin with `</dev/null`. `incus project create` waits on a stdin that isn't a terminal.
- Each commit passes `just check` and `just test`, with SPEC.md, README.md and TESTING.md changes in `docs:` commits of their own. Run `just fmt` first. Comments are one line. No semicolons in the docs.
- Nothing Virga prints names SPEC.md, README.md, TESTING.md, DESIGN.md or CONTRIBUTING.md.

## The feedback and where it goes

| Feedback | Task |
|---|---|
| The Secure Boot failure comes late, and the next run fails too | 1, 2 |
| `virga test --help` and the error name different things, and the error sends you looking | 2 |
| Output refers to SPEC.md | 2, 3 |
| Garbled suggestion for a mistyped command | 4 |
| Help sections aren't highlighted | 5 |
| The line `virga env shell` prints | 6 |
| `virga --version` prints a `v` | 7 |
| Verbose release notes | 8 |
| The hook runs everything for one `.md` file | 9 |

## Decisions this plan makes

1. **Virga finds the setting, it doesn't only fail earlier.** An early error would still make everyone on such a host set a variable. A value that is given, by `--secureboot` or `VIRGA_SECUREBOOT`, wins and nothing is tried.
2. **The firmware's variables say it.** Tried on the workstation, Incus 7.6, two machines with no medium: firmware with Secure Boot had written `CustomMode` 1.0 second after the start, and the generic firmware there never did. Both had written `BootOrder` after 1.8 seconds. So `CustomMode` means yes, and `BootOrder` without it means no. Some reads fail while the firmware writes, with `Unexpected data`. **Not yet seen on a host whose generic firmware has Secure Boot.** Task 10 shows it on the runner, and is what this decision waits on.
3. **The machine gets a project of its own,** `vg-firmware-<8 hex digits>`, so `virga env list` doesn't show it and no environment holds a setting that wasn't found yet. It is deleted before `SecureBoot` returns, after an interrupt too: `virga test` ends its test binary without cleanups, so `Ensure` takes the signals itself for those 2 seconds. Only a kill or a crash leaves one behind. Each carries its start time, and the next one deletes any older than a minute.
4. **The second run failed because an environment keeps its setting,** so `VIRGA_SECUREBOOT=true` was ignored. That stays. The late error now says to delete the environment first, for a value given wrong, an environment v0.1.0 made and a server without the API extension `instance_nvram`.
5. **cobra's suggestion is printed as cobra writes it,** over several lines, as Incus does. No parsing.
6. **`Exit codes:` stays plain in the help.** It is part of a command's description, not a section cobra draws.
7. **The release notes come from the merge commit's title,** which a Forgejo merge template sets to `<title> (#<number>)`. goreleaser then prints the message as it is, with no substitution. There is no `by @name`, because the title goes to the GitHub mirror too, where `@name` can be a stranger. The heading stays `## Changelog`, since this goreleaser has no setting for it.
8. **The hook leaves out markdown alone.** Measured on one `.md` file: 6.5 seconds now, 0.03 with the exclude and a spelling check of the changed files. A commit with any other file still runs all of `just check`.

## Review Focus

- **An environment that exists** keeps its setting and starts no extra machine. `TestEnsureKeepsAnEnvironmentsSecureBoot`, Task 2.
- **A read that fails while the firmware writes** is tried again. `TestAwaitSettingReadsAgain`, Task 1.
- **An interrupt in those 2 seconds** leaves no machine behind. `TestHostSecureBootInterrupted`, Task 1, and `TestFindSecureBootTakesAnInterrupt`, Task 2.
- **A server without `instance_nvram`** creates environments as v0.1.0 did. `TestSecureBootWithoutTheExtension`, Task 1.
- **`virga --help | less` and `NO_COLOR`** get no escape codes. `TestHelpIsPlainWithoutATerminal`, Task 5.

---

### Task 1: Find the host's Secure Boot setting

**Files:**
- Create: `substrate/firmware.go`, `substrate/firmware_test.go`
- Modify: `docs/SPEC.md` 5.2 and 15.2, `docs/TESTING.md` (the `host` row, 7 tests)
- Test: `substrate/firmware_test.go`, `test/system/host/machine_test.go`

**Interfaces:**
- Produces:

```go
// SecureBoot finds the security.secureboot that gives the host's machines firmware with Secure Boot. It is false on a server without the API extension instance_nvram, which can't tell.
func (h *Host) SecureBoot(ctx context.Context, pool string) (bool, error)
```

- Inside the package:

```go
type variables = map[string]map[string]*api.InstanceNVRAMVariable // by GUID, then name

// settingOf reads the setting from the variables the generic firmware wrote, known once it wrote enough to tell.
func settingOf(vars variables) (secureBoot, known bool)

// awaitSetting reads until settingOf knows, passing over reads that fail, for firmwareDeadline at most.
func awaitSetting(ctx context.Context, read func() (variables, error)) (bool, error)

var firmwarePoll, firmwareDeadline = 200 * time.Millisecond, 30 * time.Second
```

- [ ] **Step 1: Write the failing unit tests.**

`TestSettingOf`, with `CustomMode` under `c076ec0c-7028-4399-a072-71ee5c448b9f` and `BootOrder` under `8be4df61-93ca-11d2-aa0d-00e098032b8c`:

| Variables | secureBoot | known |
|---|---|---|
| none | | false |
| only `MTC` under `eb704011-1402-11d3-8e77-00a0c969723b` | | false |
| `CustomMode` | false | true |
| `CustomMode` and `BootOrder` | false | true |
| `BootOrder` | true | true |

`TestAwaitSettingReadsAgain`: with `firmwarePoll` at a millisecond, a `read` that fails twice, then has no variables, then `BootOrder`, gives true after 4 reads.

`TestAwaitSettingGivesUp`: with `firmwareDeadline` at 20 milliseconds, a `read` that always fails with `Unexpected data` gives an error that contains `Unexpected data`, `VIRGA_SECUREBOOT` and `--secureboot`.

`TestSecureBootWithoutTheExtension`: on a `fake.Node` whose `/1.0` lists no `instance_nvram`, `SecureBoot` is `false, nil` and `node.Requests()` has no `POST`.

- [ ] **Step 2: Run them.** `go test ./substrate -run 'SettingOf|AwaitSetting|SecureBoot'`. Expected: the build fails, `settingOf` is undefined.

- [ ] **Step 3: Implement.** `SecureBoot` does this, in order:
  1. Without the extension, return `false, nil`.
  2. Delete every project of `h.Projects()` whose key `user.virga.firmware`, an RFC 3339 time, is more than a minute old.
  3. Create the project `vg-firmware-<8 random hex digits>` with that key set to now, and defer `DeleteProject`, which takes no context and so also runs after an interrupt.
  4. Create a machine `firmware` with `security.secureboot=false`, `limits.cpu=1`, `limits.memory=512MiB` and a 1GiB root disk on `pool` as its only device, start it, and `awaitSetting` on `GetInstanceNVRAM`.

  The error at the deadline: `can't tell within 30s whether this host's UEFI firmware has Secure Boot: <last error>. Say it with VIRGA_SECUREBOOT=true or false for virga test, or with --secureboot or --secureboot=false for virga env create`.

- [ ] **Step 4: Run them again.** Same command, expected: PASS.

- [ ] **Step 5: Write the system tests** in `test/system/host/machine_test.go`. `TestHostSecureBootInterrupted` cancels the context 1 second in, wants `context.Canceled` and no project that starts with `vg-firmware-` left. `TestHostFindsSecureBoot` creates a project `vg-firmware-old` with the key an hour old, calls `SecureBoot` on the pool of `VIRGA_POOL`, and asserts:
  - the result is `suite.Settings(t).SecureBoot`, the value this host is known to need
  - it took less than 20 seconds
  - no project of `h.Projects()` starts with `vg-firmware-`

  Run: `just system host -run SecureBoot`. Expected: PASS on the workstation with `VIRGA_SECUREBOOT=true` in the shell.

- [ ] **Step 6: Update SPEC.md.** Section 5.2: how the setting is found, decisions 2 and 3, `false` no longer called the default in the table, and the short-lived project under "Virga touches only what it made". Section 15.2: a row for the assumption that firmware with Secure Boot writes `CustomMode` before `BootOrder`.

- [ ] **Step 7: Commit.** `substrate: Find the host's Secure Boot setting`, `tests: Add test for the found Secure Boot setting`, `docs: Say how the Secure Boot setting is found`.

---

### Task 2: Create environments with the found setting

**Files:**
- Modify: `env/plan.go`, `runtime/layers.go` (`Want`, `Ensure`), `harness/harness.go` (`options`, `optionsFor`, `Start`), `cli/env.go` (`envCreateCommand`), `cli/adapter.go` (`testCommand`), `install/install.go`, `test/suite/suite.go`, `test/example/example_test.go`
- Modify: `README.md`, `docs/SPEC.md` 5.2, 8.1 and 10.1
- Test: `env/plan_test.go`, `harness/harness_test.go`, `runtime/layers_test.go`, `install/install_test.go`, `test/system/adapter/adapter_test.go`, `test/system/env/cli/cli_test.go`

**Interfaces:**
- Consumes: `(*substrate.Host).SecureBoot(ctx, pool) (bool, error)`
- Produces:

```go
// in env. secureBootGiven is whether VIRGA_SECUREBOOT is set.
func SettingsFromEnv() (s Settings, secureBootGiven bool, err error)

// in runtime.Want
FindSecureBoot bool // a new environment's Settings.SecureBoot is found from the host's firmware
```

- [ ] **Step 1: Write the failing tests.**
  - `TestSettingsFromEnv`: `secureBootGiven` is false for `""`, true for `true` and for `false`.
  - `TestOptionsFor`: `options` gets `findSecureBoot`, true when nothing is set and false with `VIRGA_SECUREBOOT=true`.
  - `TestEnsureKeepsAnEnvironmentsSecureBoot` on `runtime`'s fake host, whose lab has a current snapshot: `Ensure` with `FindSecureBoot` leaves `e.Settings` as stored, and the host got no `POST /1.0/projects`.
  - `TestFindSecureBootTakesAnInterrupt` on `findSecureBoot(ctx, find func(context.Context) (bool, error)) (bool, error)` in `runtime`: a SIGINT the test sends itself while `find` waits cancels `find`'s context, and the test's process goes on.
  - `TestWaitAgentDetectsSecureBoot` keeps `node-1` and `ErrSecureBoot`, and no longer asks for `VIRGA_SECUREBOOT=true`.
  - `TestSecureBootErrorSaysWhatToDo` on `howToRecreate(err error, name string) error` in `install`, whose text for `lab` is exactly:

```
node-1: IncusOS needs Secure Boot, which this machine's UEFI firmware doesn't have. Delete the environment with virga env delete lab, then create it again with VIRGA_SECUREBOOT=true virga test, or with virga env create lab --secureboot
```

- [ ] **Step 2: Run them.** `go test ./env ./harness ./runtime ./install`. Expected: the builds fail on the new names.

- [ ] **Step 3: Implement.**
  - `ErrSecureBoot` is `IncusOS needs Secure Boot, which this machine's UEFI firmware doesn't have`. `waitAgent` returns it with the node's name, and `Nodes` passes an error that is `ErrSecureBoot` through `howToRecreate`, which wraps it with `%w`.
  - In `Ensure`, for a new environment and after `ensurePool`: when `w.FindSecureBoot`, set `settings.SecureBoot` from `h.SecureBoot(ctx, settings.Pool)`, called through `findSecureBoot`, which gives it a context that `Interrupts()` cancel, then compute `wanted` and `rt` again, since the setting is part of every key. It comes after the refusals, so a refused create still makes nothing. The run's log gets the setting that was found. Nothing is printed.
  - `env create` sets `FindSecureBoot` to `!cmd.Flags().Changed("secureboot")`, the harness to `!secureBootGiven`.
  - `suite.Settings` ignores `secureBootGiven`. `test/example` passes `--secureboot=` only when it is true.

- [ ] **Step 4: Reword the help.** In `env create`, the sentence on `--secureboot` becomes:

```
IncusOS needs Secure Boot, and create finds out which of Incus's UEFI firmwares has it
on this host. --secureboot takes the Secure Boot firmware and --secureboot=false the
generic one without finding out. Both settings are stored with the environment.
```

  In `virga test`, the paragraph on the variables becomes:

```
The scenarios run in the environment named after the topology, unless VIRGA_ENV names
another. VIRGA_RELEASE is the IncusOS release it runs. With no release named, a new
environment takes the newest on the channel VIRGA_CHANNEL names, stable when unset.

VIRGA_POOL is the storage pool of a new environment. Its Secure Boot setting is found
from the host's firmware, unless VIRGA_SECUREBOOT is true or false. An environment that
exists keeps its own, so delete it with virga env delete to change either.
```

- [ ] **Step 5: Run the unit tests again.** Same command, expected: PASS.

- [ ] **Step 6: Have two system tests find the setting.** `TestAdapterInitAndTest` sets `VIRGA_SECUREBOOT` to `""` beside `VIRGA_ENV`, so it is the first run of this feedback. Its `stale` step already fails if the layers were keyed with another setting than the stored one. `TestEnvCLI` leaves `--secureboot` out of `env create` and asserts that `suite.Open(t, name).Settings.SecureBoot` is `suite.Settings(t).SecureBoot`.

  Run: `just system adapter` and `just system env -run TestEnvCLI`, one after the other, about 9 minutes together. Expected: PASS.

- [ ] **Step 7: Update the docs.** README.md loses the warning under "Getting Started". SPEC.md 5.2, 8.1 and 10.1 say that the flag and the variable override what is found.

- [ ] **Step 8: Commit** per package: `env:`, `runtime:`, `install:`, `harness:`, `cli:`, `tests:`, `docs:`. `env` and its callers go in one commit, since the signature changes.

---

### Task 3: No documentation files in the output

**Files:**
- Create: `test/lint/no-docs-in-output.sh`
- Modify: `install/install.go:328`, `docs/SPEC.md` 7.4

- [ ] **Step 1: Write the check,** executable, in the shape of `test/lint/no-short-form-imports.sh`. It fails on a line of a `*.go` file that isn't a test, or of a `*.tmpl`, that has one of the words `SPEC`, `README`, `TESTING`, `DESIGN` or `CONTRIBUTING` outside a `//` comment. `test/` is left out: `test/ci` is Virga's own CI tool and no user runs it.

```sh
git grep --untracked -nP '^(?!.*//.*\b(SPEC|README|TESTING|DESIGN|CONTRIBUTING)\b).*\b(SPEC|README|TESTING|DESIGN|CONTRIBUTING)\b' -- '*.go' '*.tmpl' ':!*_test.go' ':!test/'
```

- [ ] **Step 2: Run it.** `test/lint/no-docs-in-output.sh`. Expected: it fails on `install/install.go:328` alone.
- [ ] **Step 3: Fix the pin's error.** Its end becomes `the node is pinned to %s. Upstream may have changed how a node picks an application's version, so try a newer Virga`.
- [ ] **Step 4: Run it again.** Expected: exit code 0.
- [ ] **Step 5: Update SPEC.md 7.4,** under "Errors name the next step": nothing Virga prints names a file of its documentation, and `just check` fails on one.
- [ ] **Step 6: Commit.** `install: Name no document in an error`, `tools: Check that no output names a document`, `docs: …`.

---

### Task 4: Readable suggestions

**Files:**
- Modify: `cli/cli.go` (`Run`), `cli/env.go` (`envCommand`)
- Test: `cli/cli_test.go`

- [ ] **Step 1: Write the failing test** `TestAMistypedCommandIsSuggested`. `virga ini` and `virga ini --help` both exit 2 with nothing on stdout and exactly this on stderr:

```
Error: unknown command "ini" for "virga"

Did you mean this?
	env
	init

virga --help shows its usage
```

  `virga list` suggests `env`. A usage error of one line, `virga status --bogus`, still ends in `. virga status --help shows its usage` on the same line.

- [ ] **Step 2: Run it.** `go test ./cli -run Mistyped`. Expected: FAIL, the text is on one line with commas.
- [ ] **Step 3: Implement.** In `Run`'s usage branch, an error whose trimmed text has a line break is printed as it is, then an empty line and the hint. Any other stays as it is now. `envCommand` gets `SuggestFor: []string{"list", "create", "shell"}`, cobra's own field.
- [ ] **Step 4: Run it again.** `go test ./cli`. Expected: PASS.
- [ ] **Step 5: Commit.** `cli: Print a suggestion on lines of its own`.

---

### Task 5: Highlighted help sections

**Files:**
- Create: `cli/help.go`, `cli/help_test.go`
- Modify: `cli/cli.go` (`root`), `go.mod`

**Interfaces:**
- Produces: `func usageTemplate() string` in `cli`, given to `root.SetUsageTemplate`, which every command inherits.

- [ ] **Step 1: Write the failing tests.** `TestHelpSectionsAreHighlighted` sets `color.NoColor = false` for the test and wants `\x1b[96;1;4mUsage:` in `virga env create --help`, and the same start before `Examples:`, `Flags:` and `Global Flags:`, and before `Available Commands:` in `virga --help`. `TestHelpIsPlainWithoutATerminal` leaves `NoColor` as the package sets it and wants no `\x1b` in either.
- [ ] **Step 2: Run them.** `go test ./cli -run Help`. Expected: the first fails.
- [ ] **Step 3: Implement.** The template is cobra's `defaultUsageTemplate` without the parts Virga has none of: aliases, command groups and help topics. Each heading goes through `color.New(color.FgHiCyan, color.Bold, color.Underline).Sprint`, the style `incus --help` prints, and keeps its colon. `fatih/color` turns itself off for `NO_COLOR`, `TERM=dumb` and a stdout that isn't a terminal. Don't import Incus's own `cmd/incus/color`, which brings its translations along.
- [ ] **Step 4: Run them again.** `go test ./cli`. Expected: PASS, the test at `cli/cli_test.go:518` among them, which reads `Usage:` and `Examples:`.
- [ ] **Step 5: Look at it.** `just build && dist/virga env create --help` in a terminal, beside `incus --help`.
- [ ] **Step 6: Commit.** `go.mod: Require fatih/color directly`, then `cli: Highlight the sections of the help`.

---

### Task 6: What `virga env shell` says

**Files:**
- Modify: `cli/shell.go` (`shellOn`), `cli/export_test.go` (`ShellOn` takes a `stdout io.Writer`), `docs/SPEC.md` 9
- Test: `cli/shell_test.go`

- [ ] **Step 1: Write the failing test** `TestShellSaysWhatIncusReaches`: with `SHELL=/bin/true` and no command, `ShellOn` on `lab` writes exactly this line. With a command it writes nothing.

```
incus in this shell reaches the virtual cluster in this environment. Try incus list, and exit to leave
```

- [ ] **Step 2: Run it.** `go test ./cli -run TestShellSays`. Expected: FAIL on the old text.
- [ ] **Step 3: Implement.** Only the text changes. `incus list` works whether or not the nodes are clustered yet, `incus cluster list` doesn't.
- [ ] **Step 4: Run it again.** Expected: PASS.
- [ ] **Step 5: Update SPEC.md 9,** the bullet "It prints the remote", with the new line.
- [ ] **Step 6: Commit.** `cli: Say what a shell is for`, `docs: …`.

---

### Task 7: `virga --version` without the `v`

**Files:**
- Modify: `cli/cli.go` (`root`), `.forgejo/workflows/release.yml`, `docs/SPEC.md` 7.1 and 9
- Test: `cli/adapter_test.go`

- [ ] **Step 1: Change `TestVersionFlag`:** with the version `v0.1.0-rc.1` it wants `0.1.0-rc.1\n`, and with `(devel)` it wants `(devel)\n`.
- [ ] **Step 2: Run it.** `go test ./cli -run TestVersion`. Expected: FAIL.
- [ ] **Step 3: Implement** in `root` alone, `strings.TrimPrefix(version(), "v")`. `version()` keeps its `v`, since `virga init` writes it into `go.mod`, and `TestVersionOfABuild` stays as it is.
- [ ] **Step 4: Change the workflow with it,** or the next release stops after its tag is spent. `Compare the version with the tag` sets `built=v$(dist/virga --version)`.
- [ ] **Step 5: Run both.** `go test ./cli`, then in a scratch clone with a local tag `v0.1.1`: `just build && [ "v$(dist/virga --version)" = v0.1.1 ]`. Expected: PASS and exit code 0.
- [ ] **Step 6: Commit.** `cli: Print the version without its v` with the workflow in it, since the two hold only together, then `docs: …`. The records of phase 9f in SPEC.md 14 stay as they are.

---

### Task 8: Compact release notes

**Files:**
- Create: `.forgejo/default_merge_message/MERGE_TEMPLATE.md`
- Modify: `.goreleaser.yml`, `docs/SPEC.md` 4.2

- [ ] **Step 1: Add the merge template,** one line. Forgejo takes the first line as the title and keeps its own body, `Reviewed-on: <url>`. It reads the file from the default branch.

```
${PullRequestTitle} (${PullRequestReference})
```

- [ ] **Step 2: Change the changelog** in `.goreleaser.yml`:

```yaml
changelog:
  format: "{{ .Message }}"
  filters:
    include:
      - ' \(#[0-9]+\)$'
```

- [ ] **Step 3: Try it in a scratch clone.** Merge a branch of two commits with `--no-ff -m 'Find the Secure Boot setting (#18)'`, tag it `v0.1.1` there, and run `GITEA_TOKEN=dummy GORELEASER_CURRENT_TAG=v0.1.1 goreleaser release --clean --skip=publish`. Cutting `goos` and `goarch` to one target in the clone makes it take a second. Expected in `dist/CHANGELOG.md`, and nothing else:

```
## Changelog
* Find the Secure Boot setting (#18)
```

- [ ] **Step 4: Update SPEC.md 4.2:** a line for each merged pull request with its title and number, from the merge commit's title.
- [ ] **Step 5: Commit.** `ci: Title a merge with its pull request`, `tools: Shorten the release notes`, `docs: …`.

**For the user:** the template works from the merge after this one. Give this pull request's merge the title `<title> (#<number>)` by hand, or the next notes miss it. #17 has the old title and won't be in them. When you merge with a tool and not on the web page, check the title once, since Forgejo's docs don't say whether the API uses the template.

---

### Task 9: A quick hook for markdown

**Files:**
- Modify: `prek.toml`, `docs/SPEC.md` 4.2

- [ ] **Step 1: Change `prek.toml`.** The hook `check` loses `always_run` and gets `exclude = '\.md$'`. Before it comes a hook that gets the changed files' names:

```toml
[[repos.hooks]]
id = "typos"
name = "spelling"
language = "system"
entry = "typos --force-exclude"
```

- [ ] **Step 2: Try it.** `prek run --files docs/TESTING.md` says `static analysis … Skipped` and ends well under a second. `prek run --files cli/shell.go`, `--files go.mod` and `--files README.md cli/shell.go` each run `static analysis`.
- [ ] **Step 3: Update SPEC.md 4.2:** the hook runs `just check` unless a commit changes only markdown, which gets the spelling check alone. The Tests workflow runs all of it either way.
- [ ] **Step 4: Commit.** `tools: Skip the static analysis for markdown`, `docs: …`.

---

### Task 10: Proof

`substrate`, `env`, `runtime`, `install` and `harness` are the engine, so every area is touched. The two runs are on different machines and go at the same time.

- [ ] **Step 1: Ask the user** for the go-ahead for both runs. The workstation's took 43 minutes with two environments last time, and no Go file is edited meanwhile. The runner's takes 40 to 100.
- [ ] **Step 2: On the workstation,** `VIRGA_SYSTEM_ENVS=2 just system`, with `VIRGA_SECUREBOOT=true` in the shell. Expected: every test passes. This is the host whose generic firmware has no Secure Boot.
- [ ] **Step 3: On the runner,** the Test release workflow for the branch. Expected: every test passes but `TestInstallDetectsSecureBoot`, which skips there. `TestHostFindsSecureBoot` has to find `false`. When it finds `true`, decision 2 is wrong for that firmware: stop and tell the user.
- [ ] **Step 4: The first run by hand,** on the workstation with no `VIRGA_` variable set: `virga init --virga <checkout>` and `virga test` in an empty git repository, then `virga env shell` and `virga env delete`. Expected: it passes with nothing to look up.
