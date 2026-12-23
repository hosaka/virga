# Phase 9a: The Seam, Proven on cluster-basic, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A repository's own tofu root is applied to a virtual cluster from a staged copy that holds only what git would commit, with its environment written from the machines' facts and its placement edited as data, proven by `examples/cluster-basic`: the cluster forms, the root applies to the empty cluster, and a placement edit moves the instance.

**Architecture:** An engine package `seam` lists the repository's files through git, checks the seam manifest against that list, stages the copy, writes the environment files and edits placement. A Virga module `tofu` owns one operation, `apply`, which runs tofu on the staged copy and keeps the state as its kept document, so a layer's snapshot carries the state that matches it. The staged copy's files join the key of every layer that a module working on the copy helps build. `examples/cluster-basic` is a complete small repository that uses each part once, and `just example` runs an example's scenarios through the launcher.

**Tech Stack:** Go 1.26.12, `github.com/hashicorp/hcl/v2` with `hclwrite` and `github.com/zclconf/go-cty` (new), OpenTofu 1.13.12 from mise, the provider `lxc/incus` 1.2.1, git.

**Spec:** `docs/SPEC.md` section 14 "Phase 9a", which Task 1 writes, and the sections it draws on: 7.3, 5.7 "The key", 5.5 "What a module keeps", 7.1 "External commands", 10.1. Read the sections a task names before it. Where this plan and SPEC.md disagree after Task 1, stop and say so.

The second stage, linstor on `examples/cluster-linstor`, is `2026-12-23-phase-9b-linstor-bootstraps.md`. It starts once this stage is merged. Its needs shaped three things here: `tofu.Entries`, which puts an apply into another operation's plan, `ApplyArgs.Targets`, and `seam.User`, by which a module's layer takes the staged copy into its key.

## Global Constraints

- Module path `hosaka.cc/virga`. New packages: `seam`, engine, and `tofu`, a module. `test/example` holds the examples' driver.
- Work on the branch `seam-on-cluster-basic`, from `main`, never on `main`.
- The engine imports no module, `test/lint/engine-imports-no-module.sh`. `seam`, `layer`, `runtime` and `harness` are engine code, so none of them imports `tofu`.
- **Nothing of this stage is run against a real cluster.** No command with `--cluster`. Name the remote in every incus command, `virga:` for test machines.
- **The user's own repository is closed.** Nothing here reads `~/Code/selfhosted`, and nothing is designed for it.
- **Virga never opens, copies, hashes or prints a file git ignores,** and never an environment file the manifest names. Every code path that touches the repository's files goes through `seam.List`.
- **The examples stay out of `just system` and out of both workflows.** `just example <name>` and `just example all` run them.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. `hcl/v2` is MPL-2.0 and `go-cty` is MIT, and `test/lint/licenses.sh` passes both as it stands.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values: a state's allowance is 64 KiB as stored. tofu is the mise tool `opentofu` at `1.13.12`. The provider is `lxc/incus`, constraint `~> 1.2`, locked at `1.2.1`. The app's image is `images:alpine/3.25`. The override file is `virga_override.tf`. The plugin cache is `<cache>/virga/tofu/plugins`. A run's workspace is `<state>/virga/runs/<id>/workspace/`, with the staged copy in `copy/` and the tool's own files in `scratch/`. The tofu module's kept document is named `tofu`. A layer input for a staged file is `file <path>`.
- Code comments are one line. Doc comments end with a full stop. Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `tests:` for `test/` and an example's scenarios, `tools:` for `mise.toml`, `justfile` and `test/lint`, `docs:` for `docs/`, `AGENTS.md` and an example's `README.md`, `go.mod:` for `go.mod` and `go.sum` alone. An example's HCL and adapter go in `examples: Add ...`. Every commit passes `just check` and `just test`.
- Unit tests where a temporary directory, a temporary git checkout or a fake `tofu` script is enough. What needs Incus is the example's own scenario.
- Run `just fmt` before `just check`. Keep Bash output small: `go test` through `grep -E '^(FAIL|ok|---)'`, long runs in the background with their log in a file.

## Decisions this plan makes

1. **The repository is the directory that holds `virga/`,** not the git checkout's top. For the binary that is the parent of `VIRGA_DIR`. For a test it is the parent of the directory of the `go.mod` at or above its working directory. An example inside Virga's checkout is therefore a repository of its own.
2. **The staged copy is built from `git ls-files --cached --others --exclude-standard`,** run in the repository: tracked files and untracked ones that aren't ignored, each as the working tree has it. A tracked file that is deleted in the working tree is left out. The adapter's directory is left out too, so an edit to a scenario doesn't change the copy.
3. **A directory that isn't in a git checkout is refused,** exit code 2 with nothing changed: `<dir> isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing`. There is no fallback that copies the tree, since without git's ignore rules a secret can't be told from a source file. A setup without a seam never runs git. A missing `git` command is refused the same way and named.
4. **What git lists and Virga can't stage is refused and named:** a submodule or a nested repository, a symbolic link that is absolute or leaves the repository, and anything that is neither a regular file nor a link. A link inside the repository is copied as a link.
5. **The manifest names the environment files and the placement file among the listed files.** An environment file is left out of the copy unread and written there from the facts under the same path. A path git doesn't list, an ignored one for one, is written all the same.
6. **A forgotten file is a listed file in the root that tofu loads as values and the manifest doesn't name:** `terraform.tfvars`, `terraform.tfvars.json`, `*.auto.tfvars` and `*.auto.tfvars.json`. The refusal is `<path> holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it`.
7. **Placement is one file of top-level attributes whose values are member names.** `c.Placement(t, fn)` sets them through `hclwrite` and fails the test at the call when the attribute isn't there or isn't a string. Edits last for the test's run and are applied at every staging. Literals spread over resource blocks aren't edited in this stage.
8. **An apply is an operation, `tofu.Apply`.** A scenario runs it with `c.Do`, so bindings, refusals and `c.Fails` work on it as on any other. `c.Apply` leaves the harness's table in SPEC 10.1.
9. **Every staging is fresh.** A step that works on the copy asks its action for the workspace, which lists, checks and stages again into the run's `workspace/copy`, and writes the environment anew. `workspace/scratch` survives the run's stagings.
10. **The state travels as the tofu module's kept document, and is a different kind of thing from a kept fact.** It is saved gzip then base64, so a layer's manifest copies it as it copies every kept document: restoring `platform` brings back the state that matches the machines, and restoring `clustered` brings back none. Section 5.5 defines a kept document as a small fact that may be missing. A state is neither, and 5.5 says what holds for it instead:
    - **It has an allowance, 64 KiB as stored.** The project's config is read whole by every command, and each layer's manifest holds a copy. An apply whose state is over it fails, final, after tofu ran. The state stays in its file, the document keeps naming that file, below, and the error names the size, the allowance and the path. Task 8 measures what the example's state takes.
    - **The next apply rests on it, so an apply marks itself before tofu runs.** The document is `{"state": ..., "in_flight": "<the state file tofu is writing>"}` from before tofu starts until its state is kept. An apply that finds `in_flight` set was preceded by one that never kept its state. It takes that file's content as its state when the file is there. When the file is absent and its directory is there, the earlier apply wrote no state, and it goes on from the kept one. When the directory is gone, it fails before tofu runs, final: `an apply never kept its state and <path> is gone, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore`.
    - **With no document at all it plans from no state,** which is right on a cluster nothing was applied to. Where the root's resources exist all the same, tofu can only create, Incus refuses the first resource that exists, and the step fails with tofu's error and one line more: `the apply started from no state. If this cluster holds the root's resources already, their state is lost, and restoring a layer brings back a cluster and a state that match`. Nothing is changed or destroyed on the way.
    - **It may hold secrets, an environment's alone,** which the adapter made up for the test. The module's part of the model is empty, so the state reaches no model, record or status, and no gate rests on it.
11. **tofu's own files stay outside the copy.** `TF_DATA_DIR` is `scratch/data` and the override's `backend "local"` puts the state at `scratch/terraform.tfstate`. A `.terraform/` or a state file that a repository fails to ignore is then copied and never read.
12. **tofu gets a clean environment.** Every `TF_*` variable of the caller's shell is dropped, since `TF_VAR_*` and `TF_CLI_ARGS` carry production's values. `INCUS_CONF` names a client configuration made for the step, as an external command gets, section 7.1.
13. **That client configuration lists the public image server `images`** beside the cluster, as the Incus client's own first configuration does. The provider resolves `images:alpine/3.25` from it. This changes "whose only remote" in 7.1 for external commands and `virga env shell` too.
14. **No provider override is written.** The example's provider block takes the remote's name and address from inputs, which is the contract of 7.3. The override file holds the backend alone.
15. **On a real cluster the apply is refused** by a gate, `tofu runs on an environment`. A real cluster's apply is the operator's, in their own root with their own backend.
16. **The provider is fetched once per machine.** `TF_PLUGIN_CACHE_DIR` and the example's committed `.terraform.lock.hcl` make `tofu init` work offline after the first run, measured at 0.05 seconds.
17. **The staged copy is data of the layers that use it.** A module that works on the copy implements `seam.User`. Each layer such a module helps build takes one input per staged file and, as code, the package of each environment file's writer.
18. **How a placement edit moves the instance is the provider's, and differs by version.** At 1.2.1, which the lock file pins, a changed `target` is planned as destroy and create. Upstream's `main` moves the instance in place since `fed2cd9`, "instance: Move instance on target change", merged as #513 and in no release yet. The scenario asserts where the instance is after the apply and that it runs, and nothing about how it got there. SPEC.md names 1.2.1 as the version that replaces.
19. **An example's `virga/` is what `virga init` writes, plus the seam.** A test in `adapter` renders init for the example's name and fails when `topology.yaml` differs, when `go.mod` differs apart from its `replace` line, or when a line of init's `main.go` is missing from the example's apart from the `Modules:` and `Layers:` lines and the doc comment.
20. **`just check` reaches an example** through `test/lint/examples.sh`: `tofu fmt -check` on its HCL, and from its `virga/` directory `go vet -tags virga`, `golangci-lint` with the root's configuration and `go mod tidy -diff`. `just test` runs `go test ./...` in each example's module after the root's.
21. **`just example` runs a driver, `test/example`,** behind the build tag `example`. It copies the example out of the checkout by git's list, runs `git init` in the copy, points the copy's `go.mod` at the checkout and runs `virga test` through a launcher built from the checkout.

## Review Focus

- **`seam.List` runs inside a git hook or under someone's git configuration.** `GIT_DIR`, `GIT_WORK_TREE` and `GIT_INDEX_FILE` are set while a pre-commit hook runs, and would point the listing at another tree. They are dropped from git's environment. A global excludes file still applies, as it does to `git status`. Test in Task 2.
- **The caller's shell holds production's values,** `TF_VAR_app_token`, `TF_CLI_ARGS`, `TF_WORKSPACE`, `INCUS_REMOTE`. None reaches tofu. Test in Task 6.
- **A listed path with a space, a newline or a non-ASCII name.** The listing is read NUL-separated, and the file is staged under its own name. Test in Task 2.
- **An apply that fails halfway or is interrupted.** tofu gets SIGINT and 30 seconds, and the state of what it had created is kept, so the next apply doesn't collide with it. Test in Task 6.
- **A repository that ignores nothing.** Its `.terraform/` and `terraform.tfstate` are listed and copied, and tofu reads neither. A listed `virga_override.tf` fails the step and is named. Test in Task 6.
- **A file edited between the key and the staging.** The layer is keyed on one content and built on another. Nothing catches it, and the next run finds the layer stale. No test.

---

### Task 1: SPEC.md says what this stage builds

**Files:**
- Modify: `docs/SPEC.md`: sections 4.1, 4.2, 5.1, 5.5 "What a module keeps", 5.7 "The key", 7.1 "External commands", 7.3, 8.2, 10.1, 10.2, 14
- Modify: `AGENTS.md`: "Testing / validation"

The user settled the numbering: 9a and 9b, and no other phase renumbered.

- [ ] **Step 1: Rewrite 7.3 in full.** Drop "Contract depth". Keep the three-kinds table and the last two paragraphs. Replace the bullets with decisions 1 to 15 above, in the document's voice. The staged copy's bullet reads: "**The staged copy** is built from what git would commit: tracked files and untracked ones that aren't ignored, with uncommitted changes as they are. Virga never opens, copies, hashes or prints a file git ignores." Add a subsection "The seam manifest" with the `seam.Manifest` literal of `examples/cluster-basic`, Task 7, and a subsection "The facts" with the `seam.Facts` fields, Task 3.
- [ ] **Step 2: Add section 6.6 `tofu`,** after 6.5: the module, `virga tofu apply` with `--target`, its two gates, its one step, the kept state and decisions 10 to 12 and 16, and decision 18 with the provider's version.
- [ ] **Step 3: The smaller sections.** 4.1: move `hashicorp/hcl/v2` up to "From the start" with `zclconf/go-cty`, MPL-2.0 and MIT. 4.2: tofu is pinned in `mise.toml`, `just check` formats the examples' HCL and lints their modules, `just example <name|all>` runs them. 5.1: rows for `seam` and `tofu`. 5.5: a paragraph after the kept document's bullets, "A tool's state", with decision 10 whole: that a state travels as a kept document and is none, its allowance, the mark of an apply in flight, what an apply does when the state is missing, and whose secrets it may hold. 5.7: in the key's table, replace "The staged copy of your infrastructure code joins it with the seam" with decision 17. 7.1: decision 13. 8.2: rows for the plugin cache, "until removed, deleting it costs a download of 10 MB", and for a run's workspace, "with the run's log". 10.1: drop `c.Apply` from the table and the row's text, `c.Placement(t, fn)` stays with decision 7. 10.2: a third kind in the table, "examples", proven by `just example`, on the developer's machine only.
- [ ] **Step 4: Section 14.** Replace "Phase 9: your configuration bootstraps" with two headings, each with its own Delivers, Proven by and Settles. "Phase 9a: a repository's code is applied" delivers the staged copy from git's list, the manifest, the facts, placement edits, the `tofu` module and `examples/cluster-basic`, and is proven by `just example cluster-basic`. "Phase 9b: a cluster with LINSTOR bootstraps" keeps the linstor deliverables and all four fixes the old phase 9 listed, word for word, and is proven by `just example cluster-linstor`. Reword phases 10 to 12 as the planning session's reply gave them: "this topology" and "the configuration" become `examples/cluster-linstor`, phase 10's last sentence about the configuration's own scripts goes, phase 12 loses "placement edits" from its Delivers, and "your own state module" becomes the example's.
- [ ] **Step 5: AGENTS.md.** Under "Testing / validation" add: "`just example <name>` runs an example under `examples/` on a virtual cluster. It needs what the system tests need, and tofu. The examples aren't part of `just system` or of a workflow."
- [ ] **Step 6:** `just check`, then commit as `docs: Say how a repository's code is staged and applied`.

### Task 2: `seam` lists what git would commit

**Files:**
- Create: `seam/list.go`, `seam/list_test.go`

**Interfaces:**
- Produces:

```go
// ErrNotACheckout means the repository isn't in a git checkout, or git isn't on the path.
var ErrNotACheckout = errors.New("not a git checkout")

// Entry is a file git lists.
type Entry struct {
	Path string      // slash-separated, relative to the repository
	Mode fs.FileMode // 0o644 or 0o755, or fs.ModeSymlink
	Link string      // a link's target
}

// Locate is the repository and the adapter's directory in it, from dir, "" for the working directory.
func Locate(dir string) (repo, adapter string, err error)

// List is every file of repo git would commit, sorted by path.
func List(ctx context.Context, repo string) ([]Entry, error)
```

- [ ] **Step 1: Write the failing tests** in `seam/list_test.go`, each on a `t.TempDir()` with `git init` run in it, or in its parent for the subdirectory case:
  - `TestListTakesTrackedAndUntracked`: a committed file, an untracked one, an ignored one. The list has the first two.
  - `TestListTakesTheWorkingTree`: a committed file deleted without a commit is absent. One modified is listed once.
  - `TestListOfASubdirectory`: the checkout's top is the parent, and a sibling directory's files are absent. A `.gitignore` in the parent still applies.
  - `TestListNeverOpensAnIgnoredFile`: the ignored file has mode 0, and the list succeeds.
  - `TestListReadsOddNames`: files named `a b.tf`, `é.tf` and one with a newline are listed under their own names.
  - `TestListIgnoresTheCallersGitVariables`: with `GIT_DIR`, `GIT_WORK_TREE` and `GIT_INDEX_FILE` set to another checkout through `t.Setenv`, the list is still the repository's.
  - `TestListRefuses`: a table. A directory outside any checkout wraps `ErrNotACheckout` and the error has `Run git init there, nothing needs committing`. A nested repository, an absolute link, a link to `../outside` and a FIFO are each refused with their path in the error. A link to `modules/app` is listed with `Link: "modules/app"`.
  - `TestListWithoutGit`: with `PATH` empty the error wraps `ErrNotACheckout` and names `git`.
  - `TestLocate`: from `<repo>/virga` and from `<repo>/virga/sub`, each with `<repo>/virga/go.mod`, the result is `<repo>` and `virga`. A directory with no `go.mod` above it is an error.
- [ ] **Step 2:** Run `go test ./seam/ 2>&1 | grep -E '^(FAIL|ok|---)'`. Expected: FAIL, the package doesn't build.
- [ ] **Step 3: Implement `Locate` and `List`.** `List` runs `git -C <repo> ls-files -z --cached --others --exclude-standard` with `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` and `GIT_PREFIX` dropped from its environment and `GIT_OPTIONAL_LOCKS=0` added. It drops repeated paths, calls `os.Lstat` on each, skips one that doesn't exist, and refuses as decision 4 says. A link's target is judged after `path.Join` with the link's directory: refused when it is absolute or the result starts with `..`. `Locate` walks up to the first directory with a `go.mod`.
- [ ] **Step 4:** Run the tests. Expected: PASS.
- [ ] **Step 5:** Commit as `seam: List what git would commit`.

### Task 3: `seam` checks the manifest, stages the copy and edits placement

**Files:**
- Modify: `go.mod`, `go.sum` (their own commit, `go.mod: Add hcl and go-cty`)
- Create: `seam/manifest.go`, `seam/stage.go`, `seam/placement.go`, `seam/values.go`, `seam/workspace.go`, and a `_test.go` for each of the first four

**Interfaces:**
- Consumes: `Entry`, `List` from Task 2.
- Produces:

```go
// Facts are what an environment's machines have, which the environment files are written from.
type Facts struct {
	Name    string       // the environment's, and its cluster's remote in the client configuration
	Address string       // where the cluster's API answers, "https://10.71.3.11:8443"
	Domain  string
	Subnet  netip.Prefix
	Gateway netip.Addr
	Release string
	Nodes   []Node // in topology order
}

// Node is one machine's facts.
type Node struct {
	Name    string
	Address netip.Addr
	MAC     string
	Drives  map[string]string // the topology's drive name to its /dev/disk/by-id path
}

// File is an environment file: left out of the staged copy, and written there from the facts.
type File struct {
	Path  string // relative to the root
	Write func(Facts) ([]byte, error)
}

// Manifest is a repository's seam.
type Manifest struct {
	Root        string // where the tool runs, relative to the repository, "" for its top
	Placement   string // the placement file, relative to the root, "" for none
	Environment []File
}

func (m Manifest) Validate() error                                  // what needs no file: paths relative and inside, writers set, no path twice
func (m Manifest) Check(entries []Entry) error                      // against git's list, decisions 5 and 6
func (m Manifest) Staged(entries []Entry, adapter string) []Entry   // without the environment files and the adapter's directory
func (m Manifest) Packages() []string                               // the import path of each writer's package, each once, sorted
func (m Manifest) Stage(repo, dir string, staged []Entry, f Facts, edits []Edit) error

// Sum is the hash of a staged file: its mode and content, or a link's target.
func Sum(repo string, e Entry) (string, error)

// Values is a tfvars file of v, its attributes sorted by name.
func Values(v map[string]any) ([]byte, error)

// Edit sets one placement attribute to a member.
type Edit struct{ Name, Member string }

// Placement collects a scenario's placement edits.
type Placement struct{ /* edits */ }

func (p *Placement) Set(name, member string)
func (p *Placement) Edits() []Edit

// CheckEdits refuses an edit of an attribute that file, the placement file's content, lacks or holds as anything but a string.
func CheckEdits(name string, file []byte, edits []Edit) error

// User is a module whose steps work on the staged copy, which is then data of every layer the module helps build.
type User interface{ StagedCopy() }

// Workspace is a run's staged copy and the directory beside it that a tool keeps its own files in.
type Workspace struct {
	Dir     string   // the staged repository
	Root    string   // the root in it, where the tool runs
	Scratch string   // kept across the run's stagings
	Env     []string // the environment of a process that reaches the cluster
	Facts   Facts
	// unexported: what Close runs
}

func NewWorkspace(dir, root, scratch string, env []string, f Facts, closed func() error) *Workspace
func (w *Workspace) Close() error
```

- [ ] **Step 1:** `go get github.com/hashicorp/hcl/v2 github.com/zclconf/go-cty`, `go mod tidy`, `just check`, commit `go.mod` and `go.sum` alone.
- [ ] **Step 2: Write the failing tests.**
  - `TestValidate`: a table of refusals: an absolute `Root`, a path with `..`, a `File` with no `Write`, a path named twice, the placement file named as an environment file.
  - `TestCheckFindsAForgottenFile`: the list has `environment.auto.tfvars`, `placement.auto.tfvars` and `extra.auto.tfvars`, the manifest names the first two. The error is decision 6's text with `extra.auto.tfvars`. With the manifest's path misspelled, the error names `environment.auto.tfvars`. `terraform.tfvars` and `x.auto.tfvars.json` are forgotten the same way, `modules/app/y.auto.tfvars` isn't, since tofu loads values from the root alone.
  - `TestCheckNeedsThePlacementFile`: a `Placement` git doesn't list is refused. An environment path git doesn't list passes.
  - `TestStagedLeavesOutTheEnvironmentAndTheAdapter`.
  - `TestStage`: a checkout with `main.tf`, an executable `run.sh`, a link, `environment.auto.tfvars` with mode 0 and an ignored file with mode 0. The copy has the first three with their modes, the environment file holds what `Write` returned with mode 0600, the ignored file is absent, and a file left in `dir` from an earlier staging is gone.
  - `TestStageAppliesEdits`: `placement.auto.tfvars` with `app_member = "node-2"` and a comment above it. After `Edit{"app_member", "node-3"}` the copy's file has `node-3` and the comment, and the repository's file is unchanged.
  - `TestCheckEdits`: an attribute the file lacks is refused as `placement.auto.tfvars has no attribute <name> to set`, and one whose value is a list as `... is not a string`.
  - `TestSum`: the hash changes with the content and with the exec bit, and a link's with its target.
  - `TestValues`: `Values(map[string]any{"members": []string{"node-1"}, "cluster": map[string]string{"remote": "x"}, "n": 3})` parses back through `hclwrite` to the same values, with `cluster` before `members`.
  - `TestPackages`: a manifest whose writers are a named function and a closure of this test package gives `["hosaka.cc/virga/seam"]`.
- [ ] **Step 3:** Run them. Expected: FAIL.
- [ ] **Step 4: Implement.** `Stage` removes everything in `dir`, copies each staged entry, writes each environment file under `<dir>/<Root>/<Path>` and applies the edits to the copy's placement file. `Packages` takes each writer's name from `runtime.FuncForPC` and cuts it at the first `.` after its last `/`. `Values` goes through JSON to `cty` with `ctyjson.ImpliedType`, then `hclwrite`'s `SetAttributeValue`. The value-file patterns of decision 6 are one package-level list.
- [ ] **Step 5:** Run the tests. Expected: PASS. Commit as `seam: Check the manifest, stage the copy and edit placement`.

### Task 4: A layer takes the staged copy into its key

**Files:**
- Modify: `layer/key.go` (`Data`, `Layer.data`), `layer/key_test.go`

**Interfaces:**
- Consumes: `seam.User`.
- Produces: `layer.Data.Staged func() (inputs []Input, roots []string, err error)`, nil for a setup without a seam.

- [ ] **Step 1: Write the failing tests** in `layer/key_test.go`, with a test module that implements `seam.User` and owns the intent of a layer `platform` above `clustered`:
  - `TestWantedTakesTheStagedCopy`: with `Staged` returning `file main.tf` and the root `example.test/x/virga`, `platform`'s manifest has that input and the coder was asked for that root, and `clustered`'s has neither. Changing the input's hash changes `platform`'s key and leaves `clustered`'s.
  - `TestWantedAsksForTheStagedCopyOnce`: two layers that both use it call `Staged` once.
  - `TestWantedWithoutASeam`: `Staged` nil and a `seam.User` among the builders is an error, `layer platform: module <name> works on the staged copy and the setup has no seam manifest`.
  - `TestWantedPassesOnAStagingRefusal`: an error from `Staged` that wraps `seam.ErrNotACheckout` comes back wrapped.
  - `TestDiff` gains a case: a changed `file main.tf` reads `file main.tf changed`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3: Implement** in `Layer.data`, after the builders' loop. `Wanted` wraps `d.Staged` in `sync.OnceValues`.
- [ ] **Step 4:** Run. Expected: PASS. Commit as `layer: Key a layer on the staged copy its modules work on`.

### Task 5: A run stages the workspace

**Files:**
- Modify: `plan/plan.go` (`Action`), `runtime/target.go` (`FactsOf`), `topology/` and `incusos/storage.go` (`VirtualDriveID`), `runtime/client.go`, `runtime/run.go`, `runtime/layers.go`, `virga.go`, `cli/cli.go`, `cli/env.go`, `harness/harness.go`
- Create: `runtime/workspace.go`, `runtime/workspace_test.go`, `harness/placement.go`
- Test: `runtime/client_test.go`, `runtime/target_test.go`, `harness/harness_test.go`, `cli/cli_test.go`

**Interfaces:**
- Consumes: Tasks 2 to 4.
- Produces:

```go
// package plan, new fields of Action
Workspace func(ctx context.Context) (*seam.Workspace, error)              // stages the repository anew for the run's environment
Kept      func(ctx context.Context, module string) (json.RawMessage, error) // what the module keeps now, nil when nothing
Log       func(lines ...string)                                           // lines for the run's log alone

// package runtime. module.Target is unchanged: env and install import module, so seam there would put it into empty's and installed's keys.
Options.Seam  *seam.Manifest                                 // nil without one
Options.Facts *seam.Facts                                    // an environment's, without Address. nil for a real cluster.
func FactsOf(e *env.Env) seam.Facts                           // set wherever ForEnv(e) builds a run's target
Layers.Staged func() ([]layer.Input, []string, error)        // for layer.Data.Staged
func Staged(m *seam.Manifest, dir string) func() ([]layer.Input, []string, error) // nil for a nil m
func (r *Run) SetPlacement(edits []seam.Edit)

// package virga and cli
Setup.Seam, cli.Config.Seam *seam.Manifest

// package harness
func (c *Cluster) Placement(t testing.TB, fn func(p *seam.Placement))
```

- [ ] **Step 1: Write the failing tests.**
  - `runtime`, `TestClientConfigListsTheImageServer`: the written `config.yml` has the remote `images` at `https://images.linuxcontainers.org`, protocol `simplestreams`, public, and the default remote is still the target's.
  - `runtime`, `TestFactsOf`: for an environment of the reference topology the facts have its name, domain, subnet, gateway, release, and three nodes with the addresses of `e.NodeAddress`, the MACs of `e.MAC` and `Drives["data"]` equal to the id `incusos.DriveID` gives a virtual drive. `runtime` can't import a module, so the virtual form moves to `topology` as `VirtualDriveID(d Drive) string` and `incusos.DriveID` calls it.
  - `runtime`, `TestWorkspaceStages`: a run with a seam, a fake target and a checkout in a temporary directory. `Workspace` returns the copy under `<run dir>/workspace/copy`, `Root` inside it, `Scratch` beside it with mode 0700, `Env` with `INCUS_CONF`, and facts with `Address`. A file written to `Scratch` survives a second call and a file written to the copy doesn't. `Close` removes the client configuration.
  - `runtime`, `TestWorkspaceRefuses`: no seam, `this setup has no seam manifest`. A target that isn't virtual, `the workspace is staged for an environment, and <name> is a real cluster`. Both are `plan.IsFinal`.
  - `runtime`, `TestWorkspaceAppliesTheRunsPlacement`: after `SetPlacement`, the copy's placement file has the edit.
  - `runtime`, `TestStagedGivesOneInputPerFile`: the inputs are `file <path>` sorted by path, without the environment file and the adapter's directory, and the roots are the manifest's packages.
  - `runtime`, `TestKept`: an action's `Kept` returns the document its `Keep` saved.
  - `harness`, `TestPlacementFailsAtTheCall`: a setup with no seam, a manifest with no placement file, and an attribute the file lacks each fail the test, through the package's recording `testing.TB`.
  - `cli`, `TestEnvCreateOutsideACheckoutIsRefused`: with a seam, a layer that uses it and a directory outside any checkout, `virga env create --layer platform` exits 2 with decision 3's text before it makes sure of the pool, as a binary that can't tell its code does, section 5.7. A manifest's `Check` refusal ends it the same way. `virga env create --layer clustered` there is not refused, since `clustered` doesn't use the copy.
  - `runtime`, `TestAnOperationOfASeamUserChecksTheRepositoryFirst`: an operation in which a module that is a `seam.User` takes part, on a repository with a forgotten file. It is refused, `plan.IsRefused` or what a gate's refusal is here, exit code 2 through the CLI, no record is written and no step ran. The same operation with no `seam.User` taking part never runs git. The check lists and calls `Manifest.Check`, and copies nothing.
  - `runtime`, `TestALayerWhoseRepositoryCannotBeStagedHasNoKey`: an environment with `clustered` and a layer that takes the staged copy, run from a directory outside a checkout. `snapshot list` shows that layer stale with the refusal as its one reason, and `clustered` current. `restore clustered` works. A restore of the other needs `--reuse-stale`, and its build and a `prune` exit 2, as section 5.7 rules for a binary that can't tell its code.
  - `runtime` and `env`, `TestAnEnvironmentNamedImagesIsRefused`: `images` is refused as a name wherever `local` is, since every client configuration has a remote of that name, decision 13.
  - `cli`, `TestASetupWhoseModuleNeedsASeamIsRefused`: a module that is a `seam.User` and a nil `Seam` exit 2 with `module <name> works on the staged copy and the setup has no seam manifest`. `TestASeamThatDoesNotValidateIsRefused` exits 2 with the manifest's error.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3: Implement.** `Run.workspace(ctx)` observes the cluster once for `ClientConfig`, takes `Facts.Address` from the first address `endpoint` gives, and holds interrupts from `Close`'s start until the configuration is gone, as `Command.carry` does. `Run.action` sets the three new fields. The three `layer.Data{` literals in `runtime/layers.go` get the layers' `Staged`. `virga.Run` and `harness.Start` pass the setup's seam to `runtime.Options.Seam` and `runtime.Staged(seam, dir)` to the layers, where `dir` is `VIRGA_DIR` for the binary and `""` for a test. Both run `Manifest.Validate` and the `seam.User` check where they run `layer.Check`. `c.Placement` reads the placement file from the repository, which git lists, runs `seam.CheckEdits` and hands the run every edit made so far, a later one of a name replacing the earlier.
- [ ] **Step 4:** Run `just test 2>&1 | grep -E '^(FAIL|ok)'`. Expected: every package `ok`.
- [ ] **Step 5:** Commit per package: `plan: Give a step the workspace, its kept document and the log`, `topology: Name a virtual drive's id`, `runtime: Stage a run's workspace`, `virga: Take a setup's seam`, `cli: ...`, `harness: Edit placement`.

### Task 6: The `tofu` module

**Files:**
- Create: `tofu/module.go`, `tofu/apply.go`, `tofu/export_test.go`, `tofu/apply_test.go`, `tofu/testdata/tofu` (a fake, a shell script)
- Modify: `test/lint/engine-imports-no-module.sh` (add `tofu` to the modules' pattern)

**Interfaces:**
- Consumes: `plan.Action.Workspace`, `Kept`, `Keep`, `Log`, `seam.Workspace`, `incusos.From(c).Virtual`.
- Produces:

```go
// Module runs tofu on the staged copy of the repository.
type Module struct{}                    // Name "tofu", Reads ["incusos"], an empty part, no checks
var _ seam.User = Module{}
var _ op.Owner = Module{}

// ApplyArgs are what an apply takes.
type ApplyArgs struct {
	Targets []string `flag:"target" help:"Apply this resource and what it depends on alone, as tofu's -target"`
}

// Apply applies the repository's root to an environment.
var Apply = op.New(op.Spec[ApplyArgs]{Name: "apply", Summary: "Apply the repository's tofu root to an environment", Plan: Entries})

// Entries adds an apply's gates and its step to p, for a module that applies part of the root in its part of another operation.
func Entries(p *plan.Plan, c *model.Cluster, a ApplyArgs)
```

- The gates: `tofu runs on an environment`, decision 15, with the refusal `<name> is a real cluster. Run tofu in your own root there`, and `tofu is installed`, which looks for `tofu` on `PATH` and names `mise install`.
- The step is named `tofu apply`, or `tofu apply -target=<a> -target=<b>`. It has no `Done`.
- The kept document is `type Kept struct { State string; InFlight string }`, JSON `state` and `in_flight`, both left out when empty. `State` is the state file's content, gzip then base64.
- The step's `Do`, in order:
  1. The workspace. A listed `virga_override.tf` in the root fails it, final.
  2. The state to start from, decision 10: the kept one, or the file `in_flight` names when it is set and there. `in_flight` set with its directory gone fails here, final.
  3. Write that state to `<scratch>/terraform.tfstate`, or remove the file when there is none. Keep `{state, in_flight: <that path>}`.
  4. Write `virga_override.tf` with `terraform { backend "local" { path = "<scratch>/terraform.tfstate" } }`.
  5. Run `tofu init -input=false -no-color`, then `tofu apply -input=false -auto-approve -no-color` with the targets, both in the workspace's root.
  6. Read the state file, whether the apply failed or not. Over the allowance as stored: fail, final, and leave the document as step 3 kept it. Else keep `{state}`, or nil when tofu left no file.
  7. Close the workspace. An apply that failed after it started from no state adds decision 10's line to its error.
- tofu's environment is the workspace's `Env` without any `TF_*` variable, plus `TF_DATA_DIR=<scratch>/data`, `TF_PLUGIN_CACHE_DIR=<cache>/virga/tofu/plugins`, which is created, and `TF_IN_AUTOMATION=1`.
- Every line tofu prints goes to `Log`. The step says tofu's last line of stdout that isn't blank. A failure is final and carries stderr's last 20 lines.
- On a cancelled context tofu gets SIGINT and 30 seconds, `cmd.Cancel` and `cmd.WaitDelay`.

- [ ] **Step 1: Write the fake.** `tofu/testdata/tofu` appends its arguments, its working directory and its environment to the file `$FAKE_TOFU_LOG` names, writes `{"serial": 1}` to the state path it reads from `virga_override.tf` on `apply`, and exits with `$FAKE_TOFU_EXIT` when its first argument is the one `$FAKE_TOFU_FAIL` names. `export_test.go` lets a test set the command's name.
- [ ] **Step 2: Write the failing tests** with an action whose `Workspace` stages a temporary checkout:
  - `TestApplyRunsInitThenApply`: the fake saw `init` then `apply -input=false -auto-approve -no-color`, both in the copy's root, and `-target=a -target=b` for `Targets`.
  - `TestApplyKeepsTheState`: the kept document decodes to what the fake wrote. A second apply finds that content at the state path before it runs.
  - `TestApplyWithNothingKeptStartsFromNoState`: a state file left in `Scratch` is gone before `init`. With `FAKE_TOFU_FAIL=apply` the error ends with decision 10's line about no state, and an apply that started from a kept state and fails doesn't have it.
  - `TestApplyMarksItselfInFlight`: the fake, on `apply`, copies what `Kept` returns at that moment. It has `in_flight` with the state path, and after the step the document has none.
  - `TestApplyAfterOneCutShort`: three cases of a kept `in_flight`. Its file is there: the fake starts from that file's content, not from `state`. The file is absent and its directory is there: it starts from `state`. The directory is gone: the step fails before the fake runs, final, with decision 10's text and the path.
  - `TestApplyOverTheAllowance`: the fake writes a state of 100 KiB of random bytes, which gzip can't shrink. The step fails, final, and names the size, `64 KiB` and the path. The file is still there and the document still has `in_flight`. A state of 100 KiB of one repeated byte is kept.
  - `TestApplyKeepsTheStateOfAFailedApply`: with `FAKE_TOFU_FAIL=apply` the step's error is final and has the fake's stderr, and the state is kept.
  - `TestApplyDropsTheCallersTofuVariables`: with `TF_VAR_app_token`, `TF_CLI_ARGS`, `TF_WORKSPACE` and `INCUS_REMOTE` set, the fake's environment has none of them, and has `TF_DATA_DIR` and the state path outside the copy.
  - `TestApplyRefusesAnOverrideFileOfItsName`.
  - `TestApplyInterrupted`: the fake sleeps, the context is cancelled, the fake got SIGINT and the state it had written is kept.
  - `TestGates`: on a recorded model with `Virtual` false the first gate refuses, and with `PATH` empty the second names `mise install`.
  - `TestEntriesAddsToAnotherPlan`: `Entries` on a plan that has steps adds one step after them, and two calls with different targets add two names.
- [ ] **Step 3:** Run. Expected: FAIL.
- [ ] **Step 4: Implement.**
- [ ] **Step 5:** Run the tests and `just check`. Expected: PASS. Commit as `tofu: Apply the repository's root to an environment` and `tools: Count tofu among the modules`.

### Task 7: `examples/cluster-basic`

**Files:**
- Create: everything under `examples/cluster-basic/` below
- Create: `test/lint/examples.sh`, `adapter/examples_test.go`
- Modify: `mise.toml` (`opentofu = "1.13.12"`), `justfile` (`check` needs `tofu`, `test` runs the examples' modules)

**Interfaces:**
- Consumes: `virga.Setup.Seam`, `seam.Manifest`, `seam.Values`, `tofu.Apply`, `harness.Cluster.Placement`.
- Produces: the layer `platform` and the environment `cluster-basic`, which Task 8's driver runs.

- [ ] **Step 1: The tools.** Add `opentofu = "1.13.12"` to `mise.toml`, `(onpath 'tofu')` to `check`, and to `test` a second line, `for m in examples/*/virga; do (cd "$m" && go test {{ args }} ./...); done`. Commit as `tools: Pin tofu`.
- [ ] **Step 2: Write the HCL,** exactly:

`examples/cluster-basic/versions.tf`:

```hcl
terraform {
  required_version = ">= 1.13.0"

  required_providers {
    incus = {
      source  = "lxc/incus"
      version = "~> 1.2"
    }
  }
}

provider "incus" {
  default_remote = var.cluster.remote

  remote {
    name    = var.cluster.remote
    address = var.cluster.address
  }
}
```

`examples/cluster-basic/backend.tf`:

```hcl
# The state lives outside the repository. In a test Virga's override file puts a local backend in its place.
terraform {
  backend "http" {
    address = "https://state.example.test/cluster-basic"
  }
}
```

`examples/cluster-basic/variables.tf`:

```hcl
variable "cluster" {
  description = "The cluster's remote in the Incus client configuration, and where its API answers."
  type = object({
    remote  = string
    address = string
  })
}

variable "members" {
  description = "Every cluster member, by name."
  type        = list(string)
}

variable "app_token" {
  description = "A secret the app reads from its environment."
  type        = string
  sensitive   = true
}

variable "app_member" {
  description = "Placement: the member the app runs on."
  type        = string
}
```

`examples/cluster-basic/main.tf`:

```hcl
# The members' own LAN as a network of the cluster, made on each member and then for all.
resource "incus_network" "uplink_member" {
  for_each = toset(var.members)

  name   = "uplink"
  type   = "physical"
  target = each.value

  config = {
    parent = "uplink"
  }
}

resource "incus_network" "uplink" {
  depends_on = [incus_network.uplink_member]

  name = "uplink"
  type = "physical"
}

resource "incus_profile" "app" {
  name = "app"

  device {
    name = "root"
    type = "disk"

    properties = {
      path = "/"
      pool = "data"
    }
  }

  device {
    name = "eth0"
    type = "nic"

    properties = {
      network = incus_network.uplink.name
    }
  }
}

resource "incus_instance" "app" {
  name     = "app"
  image    = "images:alpine/3.25"
  profiles = [incus_profile.app.name]
  target   = var.app_member

  config = {
    "environment.APP_TOKEN" = var.app_token
  }
}
```

`examples/cluster-basic/environment.auto.tfvars`:

```hcl
# What differs from one cluster to the next. Virga leaves this file out of a test and writes its own from the machines it made.
cluster = {
  remote  = "basic"
  address = "https://192.0.2.11:8443"
}

members = ["node-1", "node-2", "node-3"]

# Made up. A real one stays out of git.
app_token = "made-up-for-the-example"
```

`examples/cluster-basic/placement.auto.tfvars`:

```hcl
# Which member runs what. Operators, operations and tests edit this file alike.
app_member = "node-2"
```

`examples/cluster-basic/.gitignore`:

```
# What tofu leaves behind
.terraform/
*.tfstate
*.tfstate.*
crash.log

# Values that stay on this machine
*.private.auto.tfvars
```

- [ ] **Step 3: The lock file.** In `examples/cluster-basic`, with `TF_DATA_DIR` in the scratchpad: `tofu init -backend=false`, then `tofu providers lock -platform=linux_amd64 -platform=linux_arm64 -platform=darwin_amd64 -platform=darwin_arm64`. Commit the `.terraform.lock.hcl` it writes. Expected: `version = "1.2.1"`. This needs the network once.
- [ ] **Step 4: The adapter.** Run `go run ./cmd/virga init --virga . --name cluster-basic` from a scratch copy to get what init writes, then make `examples/cluster-basic/virga/` from it:

`go.mod`: init's, with the module `cluster-basic/virga` and `replace hosaka.cc/virga => ../../..`. `go.sum` from `go mod tidy`.

`topology.yaml`: init's, unchanged.

`main.go`: init's, with these lines changed or added:

```go
// Command virga is Virga with this repository's modules, topology and seam.

// platform is the cluster with the repository's root applied.
var platform = layer.New("platform", cluster.Clustered, tofu.Apply.With(tofu.ApplyArgs{}))

var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}, tofu.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered, platform},
	Seam:     &seamManifest,
}
```

`seam.go`:

```go
package main

import "hosaka.cc/virga/seam"

// seamManifest names the files of the root that aren't structure.
var seamManifest = seam.Manifest{
	Placement:   "placement.auto.tfvars",
	Environment: []seam.File{{Path: "environment.auto.tfvars", Write: environment}},
}

// environment is environment.auto.tfvars for a virtual cluster.
func environment(f seam.Facts) ([]byte, error) {
	members := make([]string, len(f.Nodes))
	for i, n := range f.Nodes {
		members[i] = n.Name
	}

	return seam.Values(map[string]any{
		"cluster":   map[string]string{"remote": f.Name, "address": f.Address},
		"members":   members,
		"app_token": "made-up-for-the-test",
	})
}
```

`cluster_test.go`, in place of init's:

```go
//go:build virga

package main

// TestPlacementMovesTheApp starts from the root applied to the new cluster, then moves the app by its placement.
func TestPlacementMovesTheApp(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)

	c.Check(t, cluster.Healthy)
	c.Check(t, appRunsOn("node-2"))

	c.Placement(t, func(p *seam.Placement) { p.Set("app_member", "node-3") })
	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))

	c.Check(t, appRunsOn("node-3"))
}
```

`appRunsOn(member string) model.Check` is in the same file: it holds when `cluster.From(c).Instances` has exactly one instance named `app`, on `member`, with the status `Running`. Take the field names from `cluster/state.go`.

- [ ] **Step 5: `README.md`,** 30 lines at most: what the example is, the three kinds of 7.3 with the file that is each, `virga test` and `just example cluster-basic`, that a copy outside Virga's checkout drops the `replace` line and needs `git init`, and that the provider at 1.2.1 replaces the instance on a placement edit where later releases move it.
- [ ] **Step 6: The lint.** `test/lint/examples.sh` prints `Checking the examples...`, runs `tofu fmt -check -diff -recursive examples`, and for each `examples/*/virga` runs, from that directory, `go vet -tags virga ./...`, `golangci-lint run --config "$ROOT/.golangci.yml" --build-tags virga --timeout 5m` and `go mod tidy -diff`. It fails on the first that fails.
- [ ] **Step 7: The drift test,** `adapter/examples_test.go`, `TestExamplesKeepWhatInitWrites`, decision 19, over every `../examples/*/virga`. `topology.yaml` is compared for `cluster-basic` alone.
- [ ] **Step 8: Apply it once by hand** before any scenario, to find what a reading of the provider's source can't. Build the launcher into the scratchpad, `go build -o "$SCRATCH/virga" ./cmd/virga`, and from `examples/cluster-basic` run `"$SCRATCH/virga" env create --layer platform`, in the background with its log in a file. Expected: `layer platform: built`. Before deleting, see that Incus takes a config value of the allowance's size: `incus project set virga:<the environment's project> user.virga.probe "$(head -c 65536 /dev/zero | tr '\\0' a)"`, read its length back, unset it. If Incus refuses it, stop and tell the user, since decision 10's allowance rests on it. Delete the environment afterwards with `"$SCRATCH/virga" env delete cluster-basic`. If the managed network `uplink` is refused, since it shares its name with the interface, name the network `lan` and keep `parent = "uplink"`. If Incus has no pool `data` under that name, read the name from `incus storage list virga:` through `virga env shell` and say so in the task's report, without changing the topology.
- [ ] **Step 9:** `just check` and `just test`. Commit as `examples: Add cluster-basic`, `tools: Check the examples`, `adapter: Hold the examples to what init writes`, `docs: Say what cluster-basic shows` for the README.

### Task 8: `just example`, and the stage's proof

**Files:**
- Create: `test/example/example_test.go` (build tag `example`)
- Modify: `justfile` (the `example` recipe), `test/lint/cross-build.sh` (`-tags system,example`)

**Interfaces:**
- Consumes: the launcher, `examples/*`, `seam.List` for the copy.

The recipe:

```just
[arg('name', help='A directory under examples/, or all')]
[doc('run an example on a virtual cluster (needs what `just system` needs, and tofu)')]
example name: (onpath 'go') (onpath 'git') (onpath 'tofu')
    VIRGA_EXAMPLE={{ name }} go test -tags example -count=1 -timeout 90m -v ./test/example/...
```

`TestExample` fails when `VIRGA_EXAMPLE` is unset or names no directory under `examples/`, and runs one subtest per example it takes. A subtest's steps, each a `t.Run`:

1. `copy`: build the launcher into the test's temporary directory. Copy the example by `seam.List` into `<tmp>/<name>`. Run `go mod edit -replace hosaka.cc/virga=<checkout>` in its `virga/`.
2. `no checkout`: `virga env create --layer platform` in the copy exits 2, stderr has `isn't in a git checkout` and `git init`, and `incus project list virga:` shows no project for the environment.
3. `marker`: `git init` in the copy. Write `local.private.auto.tfvars` with `app_token = "<32 random hex digits>"`, which the example's `.gitignore` ignores.
4. `scenario`: `virga test` in the copy exits 0, with `XDG_STATE_HOME=$TMPDIR/virga-example/state`. Print how long it took.
5. `nowhere`: the marker, the file's name and the SHA-256 of its content are in no file under `$TMPDIR/virga-example/state`, the staged copies, tofu's data and the logs among them, and in no value of the environment's project whose key starts with `user.virga.`, the kept state decoded from base64 and gzip first.
6. `stale`: append a comment line to the copy's `main.tf`. `virga env snapshot list cluster-basic` shows `platform` stale with `file main.tf changed` and `clustered` current. Append one to `virga/cluster_test.go`, and `platform` stays as it was.
7. `delete`: `virga env delete <name>` exits 0.

A failed step leaves the environment and names `virga env shell <name>`.

- [ ] **Step 1:** Write the driver and the recipe. `just check`. Commit as `tests: Run an example through the launcher` and `tools: Add just example`.
- [ ] **Step 2: Run it,** in the background with its log in the scratchpad: `just example cluster-basic`. Expected: PASS. Fix what it finds in the package that owns it, each fix with its test and its own commit.
- [ ] **Step 3: Run `just system` once** on the workstation, since `runtime`, `layer` and the client configuration changed under every system test. Expected: 27 tests pass. This takes about 84 minutes.
- [ ] **Step 4: Measure.** From the `scenario` step's output note the whole run, the builds of `installed`, `clustered` and `platform`, the two applies, the provider's download on a machine whose plugin cache was empty, and the size of the kept state as stored and of `platform`'s manifest, from the project's config.

### Task 9: SPEC.md as built, and the pull request

**Files:**
- Modify: `docs/SPEC.md` section 14 "Phase 9a", 10.2, 15.2

- [ ] **Step 1: "Proven by"** names `just example cluster-basic` with the commit, the release, the times of Task 8 Step 4 and each step of the driver, and the unit tests of Tasks 2 to 6 by name. "Settles" says what Task 7 Step 8 found about the network's name, that the provider at 1.2.1 replaced the instance on the placement edit, what the kept state and `platform`'s manifest take against the 64 KiB allowance, and how long the example takes.
- [ ] **Step 2: 15.2** gains a row for each thing read in upstream's source and now seen: the provider's client configuration from `INCUS_CONF`, a changed `target` planned as a replace at 1.2.1 and as a move from the release that carries `fed2cd9`, noticed by nothing since the scenario asserts the member alone, and an override's backend taking the root's place.
- [ ] **Step 3: Deferred findings.** Each review finding that isn't fixed here goes under the phase that will fix it in section 14, 9b by default.
- [ ] **Step 4:** `just check` and `just test`, commit as `docs: Describe the seam as built`.
- [ ] **Step 5: Tell the user,** before the pull request and before 9b starts: how long `just example cluster-basic` took, what `cluster-linstor` is likely to take by those numbers, and that neither counts against `just system`'s 150 minutes. Ask before pushing the branch.
- [ ] **Step 6:** Open the pull request with `fj`, titled by what it does, "Stage a repository's tofu code from git's list and apply it to a virtual cluster", with no phase number and no dates.
