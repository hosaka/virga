# How Virga is tested

This is how Virga's tests are run and written. It isn't part of the specification. `docs/SPEC.md` is, and its section 10.2 has what these tests promise.

## What a branch runs

```bash
just check
just test
just system <area>...
```

- **`just system <area>...`** runs the areas the branch touches, on the development workstation.
- **A change to a module** touches the areas that name it in the last column of the table below, and so does one to `adapter`, `cmd/virga`, `test/ci`, `test/pick` or `.forgejo/`.
- **A change to any other package** of SPEC.md section 5.1 is a change to the engine and touches every area.
- **A change under `test/system/`** touches the area of its directory, and one to `test/suite`, the helpers the areas share, touches every area.
- **A change to `linstor`, `ovn` or `tofu`** touches no area. Its proof is an example, at the end of this file.
- **A plan's proof** names the areas it ran, each with its time.

## Where the full run happens

The whole suite runs on the CI runner after a merge, by the Full run workflow, on the newest release of the stable channel. A push that changes only `docs/` and the markdown files of the repository's root starts none.

Two more workflows run the whole suite:

- **Nightly** starts by itself, on the newest build of the daily channel.
- **Test release** is started by hand for a branch, from the repository's Actions page, with an optional `release` and an optional `envs`, how many environments the run uses at once.

A full run takes the runner for more than an hour, so nobody starts one per commit. Start Test release when a phase needs it. SPEC.md section 10.2 has the workflows and section 3.3 the runner.

## The areas

An area is a directory under `test/system/` that holds one or more Go packages. The tests of a package run one after another in a process of their own, and packages can run side by side, with `VIRGA_SYSTEM_ENVS` below.

A test starts from nothing, from an environment of its own, or from the layer `clustered` of a kept environment, which has a section below.

| Area | Packages | Covers | Tests | Starts from | Minutes | A change to these touches it |
|---|---|---|---|---|---|---|
| `host` | `host` | the pool, projects, the bridge, one machine | the 5 `TestHost…` | nothing | under 1 | the engine |
| `env` | `env/cli`, `env/create` | create, delete, the lock, the schema, snapshots, the CLI on one node | the 12 `TestEnv…` | nothing, `TestEnvCLI` and `TestEnvCreateRace` install one node | 7 | the engine |
| `install` | `install/node`, `install/media` | an install, media, the pin, Secure Boot, upstream's index | the 5 `TestInstall…` | nothing, one node each, but for the test of the index, which installs none | 8 | `incusos`, the engine |
| `layer` | `layer/rebuild`, `layer/restore` | create at a layer, rebuild on another release, restore, stale and reused, outside the source, named layers | the 5 `TestLayer…` | the kept `clustered`. `TestLayerCreateAndRebuild` builds its own twice, since it asserts both builds and the deletion. | 16 | the engine |
| `cluster` | `cluster/remove`, `cluster/rejoin`, `cluster/bootstrap`, `cluster/power` | bootstrap, join, power-off and power-on, a lost node removed three ways and rejoined | the 6 `TestCluster…` | the kept `clustered`. `TestClusterBootstrap` creates its own, since it asserts that three installs run at once. | 23 | `cluster`, the engine |
| `update` | `update` | an update from the previous stable, detached, a reinstall after it, a reboot | `TestUpdateFromThePreviousStable` | its own, on the older release with `test/hooked` | 12 | `incusos`, the engine |
| `adapter` | `adapter` | the launcher, `virga init`, `virga test` | `TestAdapterInitAndTest` | its own, by its scenario | 5 | `adapter`, `cmd/virga`, the engine |
| `ci` | `ci` | `test/ci clean` | `TestCIClean` | nothing. It takes the whole host and deletes the kept environments. | under 1 | `test/ci`, `test/pick`, `.forgejo/`, the engine |

The minutes are measured on the development workstation at 135ca39, each area alone in one environment, with the kept environment's layers current. Those of `install` include the first download of the raw image, and those of `env` are without `TestEnvCreateAtOnceTakesTwoSubnets`. What each package took is in SPEC.md section 14, phase 9e.

`linstor`, `ovn` and `tofu` have no area. Their proof is an example.

What some of the tests do. The older release is the newest stable one before the release under test.

- **`TestEnvCLI`** installs one node through the CLI, reads it in every format, times out two waits and records three models.
- **`TestInstallUpstreamIndexVerifies`** verifies upstream's live index against the embedded root.
- **`TestInstallFromMedia`** builds an install image with `incusos.Media`, installs a machine from it, SPEC.md section 5.4, and reads the node at the address of its network seed with the client's certificate. The node follows its default provider. The image is made beside the release store, since it takes gigabytes, and goes with the test.
- **`TestLayerCreateAndRebuild`** creates its environment at `clustered` on the older release and starts it with `harness.Start` and `VIRGA_RELEASE` unset, which has to restore the layer on the environment's own release. Then it rebuilds it on the release under test, prunes the older layers and deletes it.
- **`TestLayerRestore`** restores `clustered` over another topology, by `harness.Start` and with a node lost.
- **`TestLayerStaleAndReused`** edits its copy of the repository, which makes `clustered` stale, and reuses the layer.
- **`TestLayerOutsideItsSource`** runs command lines outside the repository, where no layer has a key.
- **`TestLayerNamed`** takes a named layer by the command line and by a test, lists it and deletes it, and finds one taken on another refused.
- **`TestClusterBootstrap`** creates the reference topology's environment through the CLI, its three nodes installed at once as the layer `installed`. It kills a bootstrap and resumes it, then restores `installed` and starts it again to bootstrap with another founder, to join a node with its drive wiped and to fail a join. It records three models on the way. Its `founder` step kills a bootstrap first, and the restore abandons it.
- **`TestClusterPowerOffAndOn`** powers the cluster off and on, with a probe that its `stop` step stops and its `start` step starts. In between a start with a deadline of one second times out.
- **`TestClusterRemoveAndRejoin`** loses a node: killed, started again and its removal refused, killed again and removed, reinstalled and joined again, with a probe's marker on a surviving member. It records two models, then takes a named layer of the rejoined cluster and starts from it.
- **`TestClusterRemoveByCommand` and `TestClusterRemoveByHand`** do the same removal by an external command and by hand. Both use the `incus` command, through the client configuration Virga writes.
- **`TestClusterStartLeavesALostNodeDown`** removes a lost node, stops the environment and finds the node left down at `virga env start`.
- **`TestUpdateFromThePreviousStable`** installs the reference topology at `clustered` on the older release and updates it to the release under test.
  - Its `staged` step finds the pinned cluster's update refused, offers the newer release with `c.Offer`, stages it with `--stage-only` while a watcher notes how each member is read, and records `three-staged.json`.
  - It starts a probe on node-2, takes the reboot order and the probe's note from a dry run, detaches the update and waits for it in pieces. Then it checks a test module's hooks, the releases, the cluster's health and the probe's marker.
  - The detached update's process is the test binary started again. When `VIRGA_DETACHED` is set, `suite.Main` runs it as Virga with the setup that this package's `TestMain` passes.
  - Its `reinstall` step kills node-3, removes it, reinstalls it with `virga env reinstall` and joins it again with its drive wiped. It finds the environment recorded at the older release before the reinstall and at the newer one after it, and the node installed on the newer one, SPEC.md section 5.9.
  - Its last steps reboot node-2 alone and delete the environment.
- **`TestAdapterInitAndTest`** builds the launcher from the checkout, creates an adapter with `virga init --virga`, adds a module of its own to it and runs its scenario with `virga test`, which builds an environment up to `clustered`. An edit to the module then makes `clustered` stale and names the package.
- **`TestCIClean`** runs `test/ci clean` after it has made an environment whose lock names a holder on another host, a project that isn't Virga's, a state directory and an image as a media test leaves one. Without `VIRGA_CI_CLEAN` the command exits 2 with a line on stderr that names the variable and what `clean` deletes, and deletes nothing. With it the environment, the state directory and the image go, and the project stays. `clean` deletes every environment on the `virga` remote, so the test skips where the remote holds one that is neither its own nor a kept one, as a developer's machine may. Otherwise it deletes the kept ones itself first. It takes the whole host: it waits until no other system test has an environment, and the others wait for it.

## Running them

```bash
just system cluster                                            # one area
just system layer cluster                                      # two areas
just system cluster -run TestClusterBootstrap                  # one test
just system env install -run 'TestEnvCLI|TestInstallOneNode'   # tests of two areas
just system cluster -failfast                                  # stop at the first failure
VIRGA_SYSTEM_ENVS=2 just system cluster                        # in two environments at once
just system                                                    # the whole suite
```

- **The areas come first and go test's arguments after them.** The recipe refuses with exit code 2, before any test starts, an area it doesn't know, an area's name after the first flag, as the value of `-run` too, any other word that is neither a flag nor a flag's value, and a `VIRGA_SYSTEM_ENVS` that isn't a whole number from 1 up. So `just system nosuch`, `just system -run host` and `just system -v layers` run nothing.
- **A flag's value is written `-flag=value`,** `-shuffle=on` for one. Only `-run`, `-skip`, `-list`, `-count` and `-timeout` can have theirs as the next word.
- **`-run` and `-skip` pick among the tests of the areas named.** With no area named, every package is built and started, also those in which they pick nothing. So name the areas too.
- **`just system` alone is a full run.** `ci` runs first and by itself, in any run that has it, and the other packages start longest first. `TestCIClean` deletes the kept environments, so a full run starts from nothing. Where that test skips they stay, and its SKIP line names the environments it skipped for.
- **`-failfast` stops a package at its first failed test and starts no further package.** Those that run already go on, and a failed `ci` doesn't keep the others from starting. The failed test's environment is left for a look when it is a kept one, since no later test restores over it. A test that makes its own environment deletes it when it fails too, and leaves its log.
- **`VIRGA_SYSTEM_ENVS` is how many environments the tests use at once.** It is 1 when unset, since an environment takes 12 GiB of memory.
  - The host has as many places as the number says, numbered from 1. A package's process takes the lowest free one when a test first asks for an environment, and holds it until the process ends. A process whose tests ask for none takes none.
  - A process that finds every place taken waits for one and says who has them, `waiting for an environment, 1 of 1 in use: cluster/remove (pid 4711)` for one.
  - The places are the host's, whatever started the tests, so a second run beside the first is safe. It waits wherever it needs a place that the first one has. A run at 1 only ever takes place 1.
  - A place is a lock on a file in `$TMPDIR/virga-system`. Two runs with different `TMPDIR`s don't see each other's.
- **The recipe stops a package at 60 minutes,** with `-timeout`, and the wait for a place counts. A process that has waited for half of the time it had left gives up, and its test fails with who has the places. A `-timeout` of your own replaces the recipe's.
- **The whole suite took 74 minutes** on the development workstation, at 135ca39, in one environment. An earlier run of the suite took 1.3 times as long on the runner as on the workstation. SPEC.md section 14 has the runs that were measured.
- **Without `just`,** give `go test` what the recipe does: `CGO_ENABLED=0 go test -v -tags system -count=1 -p 1 -timeout 60m ./test/system/cluster/...`. `-p` is how many packages it starts at once, so it goes with `VIRGA_SYSTEM_ENVS`. With a higher `-p` the packages over the number only wait. Its own `-timeout` is 10 minutes, less than `update` takes. Run `./test/system/ci/` in a command of its own, since it waits for every other package.
- **The tests are built with `CGO_ENABLED=0`,** statically linked, which the probe needs, SPEC.md section 10.1.

What a run needs, beside what SPEC.md section 3.1 asks of the host of a virtual cluster:

- **KVM, swtpm, an Incus daemon with a btrfs pool under the remote `virga`, and the `incus` command on `PATH`.** So the tests run on the developer's machine and on the CI runner.
- **12 GiB of memory for each environment at once,** for its three nodes. `host`, `env` and `install` run one node at a time, so there it is 4 GiB.
- **Room on the pool.** A node has a 50 GiB root and a 4 GiB data drive, thin on the pool, so an environment of three nodes takes 162 GiB at most. Each environment at once can have two on the pool, the kept one of its place and the one a test makes. The pool Virga creates has 200 GiB, less than the two ceilings together.
- **The release store.** The two newest stable releases are about 1.7 GB of downloads and 8.5 GB in the store. `TestInstallFromMedia` downloads the raw image, 510 MB, the first time.
- **The internet,** for upstream's index, the downloads and the node of `TestInstallFromMedia`.

The variables a run reads:

| Variable | What it sets |
|---|---|
| `VIRGA_RELEASE` | the release under test. Unset, it is the newest on the channel. A test that needs an older one takes the newest stable release before it, SPEC.md section 10.2. |
| `VIRGA_CHANNEL` | the channel whose newest release is tested when none is named, `stable` when unset |
| `VIRGA_POOL` | the btrfs pool of the host to use. Unset, it is the pool `virga`, which Virga creates. |
| `VIRGA_SECUREBOOT` | the host's Secure Boot setting, `false` when unset, SPEC.md section 5.2 |
| `VIRGA_SYSTEM_ENVS` | how many environments the tests use at once, 1 when unset or empty |
| `VIRGA_RECORD` | the directory for the models that `TestEnvCLI`, `TestClusterBootstrap`, `TestClusterRemoveAndRejoin` and `TestUpdateFromThePreviousStable` record. Unset, they go with the test. |

`VIRGA_RECORD=$PWD/test/models` records the committed models again, all but `linstor.json`, which an example records. The path has to be absolute, since each package's tests run in its own directory. Record in one environment at a time, so the addresses in the models don't change from run to run.

What a run leaves is under `$TMPDIR/virga-system`, `/tmp/virga-system` when `TMPDIR` is unset:

- **The tests' output,** in `events/<time>-<pid>.json`, as the events of `go test -json`. `just system` prints it as it comes, each line behind its package, `[cluster/remove]` for one, and its last line names the file. `go run ./test/ci summary <file>` prints what the tests did and how long each package took. It reads `VIRGA_SYSTEM_ENVS` for the number of environments, so call it with the run's.
- **The logs of the runs of Virga that the tests start,** apart from the runs of real clusters. Each place has a state directory of its own, `state/<place>`, and a log is `virga/runs/<id>/log` in it. A test that fails in a harness call or in `suite.KeptAt` prints the path of its own. `state/0` has those of tests in no place and of the stops of kept environments.

## The kept environments

A kept environment is on the reference topology and outlasts a run. Each place has one, `sys-kept` for place 1 and `sys-kept-<n>` for place n, in the project `virga-sys-kept` or `virga-sys-kept-<n>`. It holds the layers `installed` and `clustered` for the release under test. A test that starts from a layer takes the one of its process's place with `suite.KeptAt`, in `test/suite/kept.go`, which restores the layer by its key, or builds it when the environment has none with that key. `suite.KeptAt` then deletes the snapshots that aren't current and every named layer.

- **The first test in a place that needs it builds it,** in about 4 minutes on the development workstation. A restore takes seconds.
- **It holds one release and one state of the code.** An edit that changes a layer's key, SPEC.md section 5.7, or another release has the next test build the layer again, and the earlier one is deleted.
- **A package that used it and passed stops its machines,** by force. One that failed leaves them as the failed test left them.
- **A process that takes a place begins by stopping the machines of every kept environment whose place is free,** so what a failed run left isn't one environment more than the number allows. When it can't stop one, its test fails and says why.
- **A failed run needs no cleaning up.** The next test on it restores over whatever is there: a lost node, an unfinished operation, a named layer or the lock of a dead process.
- **An interrupted run, or one that hits `-timeout`, can leave another environment,** the one of the test it was in when that test makes its own. It is named `sys-<hex>` and its machines still run, beside those the number allows. Nothing deletes it but you, with the commands below, and `TestCIClean` skips while it is there.
- **It keeps the pool and the Secure Boot setting it was created with.** A run with another `VIRGA_POOL` or `VIRGA_SECUREBOOT` still gets the old ones. Delete the environment to apply them.

Four things delete it:

- `TestCIClean`, before it runs `clean`, unless the test skips. So `just system` and `just system ci` delete every kept environment.
- `test/ci clean`, on the runner before every run
- the engine, when the layer `empty` is stale, which is when the topology changed or the code that creates an environment. It creates it again.
- you, with the command below. After a change of `env.Schema` you have to, before any system test runs. Until then every test that needs an environment fails, with an error that names the kept environment and says to delete it.

```bash
go run ./cmd/virga env start sys-kept                # a package that passed left its machines stopped
go run ./cmd/virga env shell sys-kept                # a shell whose incus reaches its cluster
incus list virga: --project virga-sys-kept           # its machines on the host
go run ./cmd/virga env delete sys-kept
go run ./cmd/virga env list                          # every environment, sys-kept-2 and a sys-<hex> an interrupted run left too
go run ./cmd/virga env delete sys-<hex>
```

**An edit in the checkout during a run** reaches some tests and not others:

- `go test` builds a package when it comes to it, not all of them at the start. An edit to Virga's code or to a test is in every package that is built after it.
- `TestLayerCreateAndRebuild`, `TestLayerRestore`, `TestLayerNamed`, `TestLayerStaleAndReused` and `TestClusterRemoveAndRejoin` take a copy of the repository as they begin, with the files git doesn't list yet, and work in it. A later edit changes none of their keys.
- Every other test that starts from a layer or builds one hashes the checkout itself. A file that takes part in a layer's key, SPEC.md section 5.7, costs the next test on the kept environment a build when it is saved during the run. Those are the files of `env`, `install`, `incusos` and `cluster` and of the packages they import, test files aside. `runtime`, `harness` and `cli` aren't among them.
- Such a file can also fail the test it is saved in: `TestClusterRemoveByCommand` in the seconds before its start and `TestAdapterInitAndTest` at its `stale` step. `TestClusterBootstrap` fails at its next restore of `installed`, but only by a file that takes part in that layer's key.

SPEC.md section 13 has why.

## Writing a system test

A feature gets a test of its own, named `Test<Area><What>` after one of the areas above. It goes in a package of that area, `test/system/cluster/power/` for one, or in a new one. `just check` fails on a test whose name isn't of its directory's area, and on a test file outside the areas' directories. The build tag on its first line keeps it out of `just test`.

```go
//go:build system

package power

func TestClusterDoesWhat(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	c := harness.Start(t, suite.Kept(t).Setup, cluster.Clustered, nil)
	c.Check(t, cluster.Healthy)
}
```

Each package also has a `TestMain`, in a file of its own:

```go
//go:build system

package power

func TestMain(m *testing.M) {
	suite.Main(m, nil)
}
```

- **A package is what runs beside others.** Its tests have one place and one environment at a time between them, so none calls `t.Parallel`. A test that takes minutes gets a package of its own, so it can run beside the rest.
- **A new package that takes minutes goes into `system_order`,** in the `justfile`, at the place its time gives it. One that isn't there runs after those that are.
- **A test starts with `suite.KeptAt(t, <layer>)`** and leans on nothing another test left. `suite.KeptAt` leaves the environment stopped and unlocked. `harness.Start` starts its cluster, and so does `suite.Kept(t).RequireCode(t, 0, "env", "start")` for a test of command lines.
- **Steps are for one story on one cluster,** each working on what the ones before it left. They are never a place to add an unrelated check.
- **It makes its own environment under the name `suite.Name(t)` gives** only when the creation, the build or the deletion is what it checks, and then it deletes it.
- **It gets an environment in no other way.** `suite.KeptAt` and `suite.Name` are what takes the process's place, and nothing counts an environment under another name.
- **`harness.Start` holds the environment's lock** until the test that called it ends. Call it in a subtest when a command line that takes the lock comes after it.
- **A test that compares keys, edits the source or takes a named layer** calls `suite.CopySource(t)` before `suite.KeptAt`, so an edit in the checkout can't reach it.
- **A check on what one start logged reads that run's log:** `before := suite.RunDirs(t)` ahead of the start, then `suite.NewLog(t, before)`. The newest run's id doesn't tell, since its time is to the second and `suite.KeptAt` starts a run of its own.
- **A test that runs an operation with `--detach`** needs its setup as the second argument of `suite.Main`, as `update` has it. The detached process is the package's test binary, and with `nil` there it exits with an error.

Excessive unit tests are discouraged.

## Examples

`just example <name>` runs an example under `examples/` on a virtual cluster, and `just example all` runs each of them. It needs what the system tests need, and tofu. The examples are no part of `just system` or of a workflow, so they run on the developer's machine alone. SPEC.md section 10.2 has the steps and the variables, and the runs' logs are under `$TMPDIR/virga-example/state`.
