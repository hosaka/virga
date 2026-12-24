# How Virga is tested

This is how Virga's tests are run and written. It isn't part of the specification. `docs/SPEC.md` is, and its section 10.2 has what these tests promise.

## What a branch runs

```bash
just check
just test
just system <area>
```

- **`just system <area>`** runs once for each area the branch touches, on the development workstation.
- **A change to a module** touches the areas that name it in the last column of the table below, and so does one to `adapter`, `cmd/virga`, `test/ci`, `test/pick` or `.forgejo/`.
- **A change to any other package** of SPEC.md section 5.1 is a change to the engine and touches every area.
- **A change under `test/system/`** touches the area of the test's file. `kept_test.go` and `main_test.go` touch both `layer` and `cluster`.
- **A change to `linstor`, `ovn` or `tofu`** touches no area. Its proof is an example, at the end of this file.
- **A plan's proof** names the areas it ran, each with its time.

## Where the full run happens

The whole suite runs on the CI runner after a merge, by the Full run workflow, on the newest release of the stable channel. A push that changes only `docs/` and the markdown files of the repository's root starts none.

Two more workflows run the whole suite:

- **Nightly** starts by itself, on the newest build of the daily channel.
- **Test release** is started by hand for a branch, from the repository's Actions page, with an optional `release`.

A full run takes the runner for more than an hour, so nobody starts one per commit. Start Test release when a phase needs it. SPEC.md section 10.2 has the workflows and section 3.3 the runner.

## The areas

A test starts from nothing, from an environment of its own, or from the layer `clustered` of the kept environment, which has a section below.

| Area | Covers | Tests | Starts from | Minutes | A change to these touches it |
|---|---|---|---|---|---|
| `host` | the pool, projects, the bridge, one machine | the 5 `TestHost…` | nothing | under 1 | the engine |
| `env` | create, delete, the lock, the schema, snapshots, the CLI on one node | the 11 `TestEnv…` | nothing, `TestEnvCLI` and `TestEnvCreateRace` install one node | 7 | the engine |
| `install` | an install, media, the pin, Secure Boot, upstream's index | the 5 `TestInstall…` | nothing, one node each, but for the test of the index, which installs none | 8 | `incusos`, the engine |
| `layer` | create at a layer, rebuild on another release, restore, stale and reused, outside the source, named layers | the 5 `TestLayer…` | the kept `clustered`. `TestLayerCreateAndRebuild` builds its own twice, since it asserts both builds and the deletion. | 16 | the engine |
| `cluster` | bootstrap, join, power-off and power-on, a lost node removed three ways and rejoined | the 6 `TestCluster…` | the kept `clustered`. `TestClusterBootstrap` creates its own, since it asserts that three installs run at once. | 23 | `cluster`, the engine |
| `update` | an update from the previous stable, detached, a reinstall after it, a reboot | `TestUpdateFromThePreviousStable` | its own, on the older release with `test/hooked` | 12 | `incusos`, the engine |
| `adapter` | the launcher, `virga init`, `virga test` | `TestAdapterInitAndTest` | its own, by its scenario | 5 | `adapter`, `cmd/virga`, the engine |
| `ci` | `test/ci clean` | `TestCIClean` | nothing. It deletes the kept environment. | under 1 | `test/ci`, `test/pick`, `.forgejo/`, the engine |

The minutes are measured on the development workstation at 135ca39, each area alone, with `sys-kept`'s layers current. Those of `install` include the first download of the raw image.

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
  - The detached update's process is the test binary started again. `TestMain` runs it as Virga with this test's setup when `VIRGA_DETACHED` is set.
  - Its `reinstall` step kills node-3, removes it, reinstalls it with `virga env reinstall` and joins it again with its drive wiped. It finds the environment recorded at the older release before the reinstall and at the newer one after it, and the node installed on the newer one, SPEC.md section 5.9.
  - Its last steps reboot node-2 alone and delete the environment.
- **`TestAdapterInitAndTest`** builds the launcher from the checkout, creates an adapter with `virga init --virga`, adds a module of its own to it and runs its scenario with `virga test`, which builds an environment up to `clustered`. An edit to the module then makes `clustered` stale and names the package.
- **`TestCIClean`** runs `test/ci clean` after it has made an environment whose lock names a holder on another host, a project that isn't Virga's, a state directory and an image as a media test leaves one. Without `VIRGA_CI_CLEAN` the command exits 2 with a line on stderr that names the variable and what `clean` deletes, and deletes nothing. With it the environment, the state directory and the image go, and the project stays. `clean` deletes every environment on the `virga` remote, so the test skips where the remote holds any it didn't make but the kept one, as a developer's machine may. Otherwise it deletes the kept one itself first.

## Running them

```bash
just system cluster                                # one area
just system cluster -run TestClusterBootstrap      # one test
just system -run 'TestEnvCLI|TestInstallOneNode'   # tests of several areas
just system cluster -failfast                      # stop at the first failure
just system                                        # the whole suite
```

- **The area comes first and go test's arguments after it.** The recipe refuses with exit code 2, before any test starts, an area it doesn't know, an area's name anywhere but first, as the value of `-run` too, and any other word that is neither a flag nor a flag's value. So `just system -run host`, `just system host env` and `just system -v layers` run nothing.
- **A flag's value is written `-flag=value`,** `-shuffle=on` for one. Only `-run`, `-skip`, `-list`, `-count` and `-timeout` can have theirs as the next word.
- **A run takes one area.** For the tests of two, name them: `just system -run 'TestCluster|TestLayer'`.
- **A `-run` after the area replaces the area's own,** so `just system layer -run Named` isn't limited to `layer`. `-skip` leaves tests of the area out.
- **A run with none of `-run`, `-skip` and `-list` is a full run.** It deletes the kept environment before its first test, and says so when there was one: `deleted the kept environment sys-kept, a full run starts from nothing`. `just system <area>` isn't one.
- **`-failfast` keeps a failed test's environment for a look,** when that is the kept one: no later test restores over it. A test that makes its own environment deletes it when it fails too, and leaves its log.
- **One run at a time uses the kept environment.** A second fails at once and says that another run uses `sys-kept`, a full run before its first test and any other in the test that takes the environment. A run claims it when it first uses it, with a lock on `$TMPDIR/virga-system/sys-kept.lock`, and holds it until the run ends.
- **A run that uses nothing of it can run beside one that does,** `just system host` for one, where the host has the memory. Two runs write their logs to one directory, though, and a check that reads the log of a start fails when the other run begins a log at the same time. The tests of `host` write none.
- **The recipe stops the tests at 150 minutes.** The whole suite took 74 minutes on the development workstation, at 135ca39. An earlier run of the suite took 1.3 times as long on the runner as on the workstation. SPEC.md section 14 has the runs that were measured.
- **The tests are built with `CGO_ENABLED=0`,** statically linked, which the probe needs, SPEC.md section 10.1.

What a run needs, beside what SPEC.md section 3.1 asks of the host of a virtual cluster:

- **KVM, swtpm, an Incus daemon with a btrfs pool under the remote `virga`, and the `incus` command on `PATH`.** So the tests run on the developer's machine and on the CI runner.
- **4 GiB of memory** for `host`, `env` and `install`, which run one node at a time, and 12 GiB for the areas that run three. A test on the kept environment can leave its machines running, one that fails for example. They take up to 12 GiB more beside the next test that makes its own, in the same run or a later one.
- **Room on the pool.** A node has a 50 GiB root and a 4 GiB data drive, thin on the pool, so an environment of three nodes takes 162 GiB at most. The pool Virga creates has 200 GiB. The kept environment stands beside the one a test makes, and their two ceilings together are over that.
- **The release store.** The two newest stable releases are about 1.7 GB of downloads and 8.5 GB in the store. `TestInstallFromMedia` downloads the raw image, 510 MB, the first time.
- **The internet,** for upstream's index, the downloads and the node of `TestInstallFromMedia`.

The variables a run reads:

| Variable | What it sets |
|---|---|
| `VIRGA_RELEASE` | the release under test. Unset, it is the newest on the channel. A test that needs an older one takes the newest stable release before it, SPEC.md section 10.2. |
| `VIRGA_CHANNEL` | the channel whose newest release is tested when none is named, `stable` when unset |
| `VIRGA_POOL` | the btrfs pool of the host to use. Unset, it is the pool `virga`, which Virga creates. |
| `VIRGA_SECUREBOOT` | the host's Secure Boot setting, `false` when unset, SPEC.md section 5.2 |
| `VIRGA_RECORD` | the directory for the models that `TestEnvCLI`, `TestClusterBootstrap`, `TestClusterRemoveAndRejoin` and `TestUpdateFromThePreviousStable` record. Unset, they go with the test. |

`VIRGA_RECORD=$PWD/test/models` records the committed models again, all but `linstor.json`, which an example records. The path has to be absolute, since the tests run in `test/system`.

The runs' logs are under `$TMPDIR/virga-system/state`, `/tmp` when `TMPDIR` is unset, apart from the runs of real clusters. Each is `virga/runs/<id>/log` there, and a test that fails in a harness call or in `keptAt` prints the path of its own.

## The kept environment

`sys-kept` is one environment on the reference topology that outlasts a run, in the project `virga-sys-kept`. It holds the layers `installed` and `clustered` for the release under test. A test that starts from a layer takes it with `keptAt`, in `test/system/kept_test.go`, which restores the layer by its key, or builds it when the environment has none with that key. `keptAt` then deletes the snapshots that aren't current and every named layer.

- **The first test that needs it builds it,** in about 4 minutes on the development workstation. A restore takes seconds.
- **It holds one release and one state of the code.** An edit that changes a layer's key, SPEC.md section 5.7, or another release has the next test build the layer again, and the earlier one is deleted.
- **A run that used it and passed stops its machines,** by force. A run that fails leaves them as the failed test left them, and a run that used nothing of it leaves them as they are. `-list` touches neither the environment nor its machines.
- **A failed run needs no cleaning up.** The next test on it restores over whatever is there: a lost node, an unfinished operation, a named layer or the lock of a dead process.
- **An interrupted run, or one that hits `-timeout`, can leave another environment,** the one of the test it was in when that test makes its own. It is named `sys-<hex>` and its machines still run. Nothing deletes it but you, with the commands below, and `TestCIClean` skips while it is there.
- **It keeps the pool and the Secure Boot setting it was created with.** A run of an area with another `VIRGA_POOL` or `VIRGA_SECUREBOOT` still gets the old ones. Delete the environment to apply them. A full run does that itself.

Five things delete it:

- a full run, before its first test, so a full run starts from nothing
- `test/ci clean`, on the runner before every run
- `TestCIClean`, before it runs `clean`, so `just system ci` deletes it too, unless the test skips
- the engine, when the layer `empty` is stale, which is when the topology changed or the code that creates an environment. It creates it again.
- you, with the command below

```bash
go run ./cmd/virga env start sys-kept                # a run that passed left its machines stopped
go run ./cmd/virga env shell sys-kept                # a shell whose incus reaches its cluster
incus list virga: --project virga-sys-kept           # its machines on the host
go run ./cmd/virga env delete sys-kept
go run ./cmd/virga env list                          # every environment, a sys-<hex> an interrupted run left too
go run ./cmd/virga env delete sys-<hex>
```

**An edit in the checkout during a run** reaches some tests and not others:

- `TestLayerCreateAndRebuild`, `TestLayerRestore`, `TestLayerNamed`, `TestLayerStaleAndReused` and `TestClusterRemoveAndRejoin` take a copy of the repository as they begin, with the files git doesn't list yet, and work in it. A later edit changes none of their keys.
- Every other test that starts from a layer or builds one hashes the checkout itself. A file that takes part in a layer's key, SPEC.md section 5.7, costs the next test on the kept environment a build when it is saved during the run. Those are the files of `env`, `install`, `incusos` and `cluster` and of the packages they import, test files aside. `runtime`, `harness` and `cli` aren't among them.
- Such a file can also fail the test it is saved in: `TestClusterRemoveByCommand` in the seconds before its start and `TestAdapterInitAndTest` at its `stale` step. `TestClusterBootstrap` fails at its next restore of `installed`, but only by a file that takes part in that layer's key.

SPEC.md section 13 has why.

## Writing a system test

A feature gets a test of its own, named `Test<Area><What>` after one of the areas above. `just check` fails on any other name. It goes in `test/system/`, in a file whose name begins with the area, `cluster_remove_test.go` for one. The build tag on its first line keeps it out of `just test`.

```go
//go:build system

package system

func TestClusterDoesWhat(t *testing.T) {
	keptAt(t, cluster.Clustered)

	c := harness.Start(t, kept().setup, cluster.Clustered, nil)
	c.Check(t, cluster.Healthy)
}
```

- **It starts with `keptAt(t, <layer>)`** and leans on nothing another test left. `keptAt` leaves the environment stopped and unlocked. `harness.Start` starts its cluster, and so does `kept().requireCode(t, 0, "env", "start")` for a test of command lines.
- **Steps are for one story on one cluster,** each working on what the ones before it left. They are never a place to add an unrelated check.
- **It makes its own environment with `name(t)`** only when the creation, the build or the deletion is what it checks, and then it deletes it.
- **`harness.Start` holds the environment's lock** until the test that called it ends. Call it in a subtest when a command line that takes the lock comes after it.
- **A test that compares keys, edits the source or takes a named layer** calls `copySource(t)` before `keptAt`, so an edit in the checkout can't reach it.
- **A check on what one start logged reads that run's log:** `before := runDirs(t)` ahead of the start, then `newLog(t, before)`. `newestLog` goes by the run's id, whose time is to the second, and `keptAt` starts a run of its own. So it is only for a run with no other in the seconds before it.

Excessive unit tests are discouraged.

## Examples

`just example <name>` runs an example under `examples/` on a virtual cluster, and `just example all` runs each of them. It needs what the system tests need, and tofu. The examples are no part of `just system` or of a workflow, so they run on the developer's machine alone. SPEC.md section 10.2 has the steps and the variables, and the runs' logs are under `$TMPDIR/virga-example/state`.
