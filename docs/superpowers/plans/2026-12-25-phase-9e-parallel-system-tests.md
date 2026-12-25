# Phase 9e: System Tests in More than One Environment, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** With `VIRGA_SYSTEM_ENVS` above 1 the system tests run in that many environments at once, so a full run is as short as the hardware allows, with every check of today's suite still made.

**Architecture:** Each area becomes a directory of Go packages, and `go test` runs packages side by side. A test process takes one of the numbered places of the host, a file lock, when a test first asks for an environment, and holds it until it exits. A place brings its own kept environment and its own state directory, so two processes share neither. `just system` starts the packages longest first and pipes `go test -json` through `test/ci log`.

**Tech Stack:** Go 1.26.12, just 1.59, Forgejo Actions. Nothing new.

**Spec:** `docs/SPEC.md` section 14 "Phase 9e" as Task 1 writes it, and sections 3.3, 8.1 and 10.2 as Task 8 leaves them. `docs/TESTING.md` isn't part of the specification. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- Work on the branch `parallel-system-tests`, from `main`, never on `main`.
- **Ask first, by name:** each change of a forge variable, each start of a workflow run, each command on the runner and each push. The user starts and cancels workflow runs. `VIRGA_SYSTEM_ENVS` stays unset on the forge until Task 10's measurements pick its value.
- **A run at 2 or more on the workstation goes through `guarded.sh`,** below, from the first one in Task 6. The workstation has 31 GiB and 1 GiB of swap. When less than 3 GiB is available the script stops the run and its machines, and that is reported, not tried again.
- The variable is `VIRGA_SYSTEM_ENVS`. Unset or empty means 1, and at 1 the packages run one after another.
- The suite enforces the number itself, however the tests were started. A process that finds no free environment waits for one.
- **The same tests, checking the same things.** The 35 tests keep their names, conditions and failure texts. One test is new, `TestEnvCreateAtOnceTakesTwoSubnets`, so the suite has 36.
- **No test goes parallel inside a package.** No `t.Parallel`.
- **The engine changes in two places,** the subnet claim in `substrate/host.go` and `env/env.go`, and `env.List`, which passes over an environment that is gone, in `env/env.go`. A need to change anything else in the engine or a module stops the task.
- **A test that fails on a fixed bound under load stops the task.** Don't raise the bound, report it. `restoreBound`, one minute, is the likeliest.
- Out of scope: layers shared between environments, and the user's own infrastructure repository, which stays closed.
- Name the remote in every incus command, `virga:`. Nothing here runs against a real cluster.
- Commits follow `CONTRIBUTING.md`, one package each, each passing `just check` and `just test`. Run `just fmt` first.
- No semicolons in the docs. Comments are one line.

## What was measured for this plan

Each test's time on the workstation at `135ca39`, from phase 9d's proof, grouped as this plan splits them:

| Package | Tests | Seconds | Environment |
|---|---|---|---|
| `update` | `TestUpdateFromThePreviousStable` | 738 | own |
| `layer/rebuild` | `TestLayerCreateAndRebuild` | 563 | own |
| `cluster/remove` | `TestClusterRemoveByCommand` 105, `TestClusterRemoveByHand` 116, `TestClusterStartLeavesALostNodeDown` 239 | 460 | kept |
| `cluster/rejoin` | `TestClusterRemoveAndRejoin` | 448 | kept |
| `layer/restore` | `TestLayerNamed` 273, `TestLayerStaleAndReused` 67, `TestLayerRestore` 64, `TestLayerOutsideItsSource` 2 | 406 | kept |
| `install/node` | `TestInstallOneNode` 154, `TestInstallPinHoldsThePreviousStable` 112, `TestInstallDetectsSecureBoot` 25, `TestInstallUpstreamIndexVerifies` 1 | 292 | own |
| `cluster/bootstrap` | `TestClusterBootstrap` | 289 | own |
| `adapter` | `TestAdapterInitAndTest` | 275 | own |
| `env/cli` | `TestEnvCLI` | 257 | own |
| `cluster/power` | `TestClusterPowerOffAndOn` | 192 | kept |
| `install/media` | `TestInstallFromMedia` | 167 | own |
| `env/create` | `TestEnvCreateRace` 133, the nine others of `env_test.go` and `env_lock_test.go` and the new one 13 | 146 | own |
| `host` | the 5 `TestHost…` | 6 | own |
| `ci` | `TestCIClean` | 2 | the whole host |

A simulation with these times and 241 seconds for each kept environment's build gives a full run of 75 minutes at 1, 40 at 2, 29 at 3 and 22 at 4. The 74 minutes measured at `135ca39` fit the first. No split beats the 738 seconds of the update test. These are predictions, Tasks 9 and 10 measure.

Tried on Go 1.26.12 and on the workstation's Incus:

- `go test` starts packages in the order given, takes one given twice once, and with `-failfast` starts no further package after a failure, at any `-p`.
- Linking one more test binary costs about a second.
- A layer's key comes from `go list` over the layer's packages, `layer/code.go`, so every test binary gets the same key for the same kept environment.
- Two `env.Create` in the same instant pick the same subnet, 3 times out of 3. The second fails: `creating bridge vg-902dbb35: The DNS and DHCP service exited prematurely: exit status 2 ("dnsmasq: failed to create listening socket for 10.171.1.1: Address already in use")`. They never share it. With Task 2's change both succeed, 3 out of 3.

## Decisions this plan makes

1. **One kept environment for each place.** Place 1 has `sys-kept`, place n has `sys-kept-<n>`. A process in place n is the only one that can be in it, so the place is the claim and nobody waits for a kept environment while an environment is free. It costs one more build of `installed` and `clustered` for each place, about 4 minutes of that place's time, once in a full run and never again on a workstation. The other way, one `sys-kept` for all, makes 25 minutes of tests a chain that can't get shorter.
2. **A process takes its place when a test first calls `suite.Name` or `suite.KeptAt`,** not in `TestMain`. No test gets an environment any other way. A package in which `-run` picks nothing, `-list` and a detached run then take none.
3. **`ci` takes the whole host.** Every place holder also holds a shared lock on one file, and `TestCIClean` takes that lock exclusively through `suite.Alone`. `just system` runs `ci` first and by itself, in a `go test` of its own.
4. **The tests no longer delete the kept environment before a full run.** On the runner the workflows' `clean` does it. On a workstation `TestCIClean` does it as it does today, and since it now runs first, a full run there still starts from nothing. It doesn't where that test skips, because the remote holds someone's environment, and the SKIP says so.
5. **`-timeout` covers the wait.** Go kills a package's process by a clock that starts with the process, so nothing in the process can put the wait outside it. A process gives up waiting once half of what `-timeout` leaves is gone, and says who holds the places. A test therefore never starts with too little time left to delete its environment. `just system` passes 60 minutes, for each package now and no longer for the run. A package takes 18 at most on the runner so far. One that hangs in a run at 1 still ends inside the job's 170.
6. **Each place has its own state directory,** `$TMPDIR/virga-system/state/<place>`. The checks that read "the log of the one new run" and `virga operation list` then see one process. A detached run inherits its parent's. It ends today's rule that two runs must not write logs at once.
7. **The release store stays shared.** It writes through a temporary file and a rename, so two processes that both miss a file download it twice and one copy stays. That wastes a download and is never wrong. It gets an entry in section 13.
8. **The detached run is `suite.Main`'s second argument.** Only `update` passes a setup. In any other package a process started with `--detach` exits 1 and says so. Without that it would run the package's tests again.
9. **A process that takes a place first stops the machines of every kept environment whose place nobody holds,** its own among them. A failed package leaves them running for a look, and they would be an environment more than the setting allows. After a failure at 2 that is true of place 2 as well, which a run at 1 never takes.
10. **`FreeSubnet` also passes over an interface that is gone.** It reads every interface of the host, taps of virtual machines included, one by one. Another environment that stops a machine meanwhile makes the read a 404 and the create fails. `env.List` does the same for an environment that is deleted between the read of the projects and the read of its keys. At 2 that isn't rare: `TestEnvCLI`'s `list` step runs `virga env list`, `TestEnvSchema` calls `env.List`, and the process beside them deletes environments.
11. **Helpers two packages use move to `test/suite`,** beside `test/pick` and `test/hooked`, so that every directory under `test/system` is an area. It has no build tag, so its locks are unit tested by `just test`.
12. **Events are kept on every run,** passed ones too. A run's times are what section 14 needs, and the summary prints them.

## Review Focus

1. **Two runs beside each other with different settings,** `just system layer` at 1 during a full run at 2. The one at 1 may only use place 1 and waits for it. `TestTakePlaceOfTwoSettings`, Task 3.
2. **A run after one that failed on a kept environment.** Its machines still run, and the next run mustn't have one environment more than the setting, also when it runs at 1 and place 2 failed. `TestIdlePlace`, Task 3, and Task 6 Step 7.
3. **The events file can't be written,** a full `/tmp` for one. The tests go on, the log streams, and the run ends red. `TestLogGoesOnWhenItCantKeepTheEvents`, Task 5.
4. **Ctrl-C during a run at 2.** The formatter prints what the tests still say, both places are free afterwards. Task 6 Step 6.
5. **A package nobody added to the recipe's order.** It still runs. Task 6 Step 5 counts the tests.

## File structure

| File | Holds |
|---|---|
| `test/suite/place.go`, `place_test.go` | the places: the setting, the locks, the wait |
| `test/suite/suite.go` | `Main`, `Alone`, `Name`, the host, what the run takes, checks on an environment, `Steps` |
| `test/suite/kept.go` | the kept environment of the process's place, `OnEnv` |
| `test/suite/command.go` | running a command line, the runs' logs, reading what was printed |
| `test/suite/source.go` | the checkout and its copy |
| `test/suite/cluster.go` | a node's client, the probe, losing and removing a member, `Recording` |
| `test/system/<area>/[<package>/]*_test.go` | the tests, and helpers only that package uses |
| `test/ci/log.go`, `log_test.go` | the formatter |
| `test/ci/events.go`, `events_test.go` | reading the raw events for the summary |

## The scripts that measure

Three files in one directory outside the repository. All three were tried, the sampler on both machines.

```bash
# sample.sh: every 30 seconds the time, the CPU's busy, idle and I/O wait ticks, MiB of memory and of the pool in use
every=${1:-30} pool=${2:-/var/lib/incus/storage-pools/ci}
cpu() { read -r _ u n s i w q sq st _ < /proc/stat; echo $((u + n + s + q + sq + st)) "$i" "$w"; }
read -r b0 i0 w0 < <(cpu)
while sleep "$every"; do
  read -r b i w < <(cpu)
  mem=$(awk '/^MemTotal/ {t = $2} /^MemAvailable/ {a = $2} END {print int((t - a) / 1024)}' /proc/meminfo)
  used=$(df -m --output=used "$pool" | tail -1)
  echo "$(date +%s) $((b - b0)) $((i - i0)) $((w - w0)) $mem $used" || exit
  b0=$b i0=$i w0=$w
done
```

```bash
# eval.sh <samples> <from> <to>, the two times from the summary's Ran line
awk -v from="$(date -d "$2" +%s)" -v to="$(date -d "$3" +%s)" '
  $1 >= from && $1 <= to {
    t = $2 + $3 + $4; n++; idle += $3 / t; io += $4 / t
    if ($4 / t > iomax) iomax = $4 / t
    if ($2 / t >= 0.8) busy++
    if ($5 > mem) mem = $5
    if ($6 > pool) pool = $6
  }
  END { printf "samples %d, idle %.0f%%, busy at 80%% or above %d, I/O wait %.1f%% mean %.1f%% most, memory %.1f GiB most, pool %.0f GiB most\n", n, 100 * idle / n, busy, 100 * io / n, 100 * iomax, mem / 1024, pool / 1024 }' "$1"
```

```bash
# guarded.sh <samples> <command>...: samples the workstation during a run, and stops the run when less than 3 GiB is available
samples=$1; shift
least=${LEAST:-3145728} here=$(dirname "$0")
bash "$here/sample.sh" 30 /var/lib/incus/storage-pools/virga-btrfs > "$samples" & sampler=$!
trap 'kill $sampler' EXIT
set -m
"$@" & run=$!
while kill -0 $run 2> /dev/null; do
  if [ "$(awk '/^MemAvailable/ {print $2}' /proc/meminfo)" -lt "$least" ]; then
    kill -TERM -- -$run
    for project in $(incus project list virga: -f csv -c n | grep '^virga-sys-'); do incus stop virga: --project "$project" --all --force; done
    echo "STOPPED: less than $((least / 1024)) MiB of memory was available" >&2
    exit 3
  fi
  sleep 2
done
wait $run
```

On the workstation: `VIRGA_SYSTEM_ENVS=2 bash guarded.sh samples.txt just system`. It exits with the run's code, or 3 when it stopped the run. On the runner nothing is written and the sampler ends with its connection: `ssh -o ServerAliveInterval=30 forgejo-runner-3 'bash -s 30' < sample.sh > samples-2.txt`.

---

### Task 1: SPEC.md has the stage

**Files:**
- Modify: `docs/SPEC.md` section 14, a new entry after "Phase 9d"

- [ ] **Step 1: Write "### Phase 9e: system tests in more than one environment".** In this order: one sentence that it is a stage between two phases that changes how Virga's own tests run. **Delivers:** the setting and its default, the places, a kept environment and a state directory for each, the areas as directories, the order of the packages, the streamed log and the kept events, the subnet claim with its cause from "What was measured", and decision 10's two reads that pass over what is gone. Then the split and the times of the table above, with the predictions marked as such. No **Proven by** yet.
- [ ] **Step 2: `just check`, then commit** `docs: Add phase 9e, system tests in more than one environment`.

### Task 2: Environments are made, listed and deleted beside each other

**Files:**
- Modify: `substrate/host.go` (`FreeSubnet`), `env/env.go` (`Create`, `build`, `List`)
- Create: `internal/fake/remote.go`, `env/list_test.go`
- Test: `substrate/host_test.go`, `test/system/env_test.go`
- Modify: `test/system/host_test.go`, `host_machine_test.go`, `install_media_test.go`

**Interfaces:**
- Produces: `func (h *Host) ClaimSubnet(create func(subnet netip.Prefix) error) error`. It calls `create` with a free subnet, and again with the next one when a network took the first meanwhile.
- Produces, for the tests of `substrate` and `env`: `func (n *Node) AsRemote(t testing.TB, extensions ...string)` in `internal/fake`. It serves `/1.0` with those API extensions and points Incus's client configuration at the node as the remote `virga`, which is what `hostOf` in `substrate/host_test.go` does today. `hostOf` then calls it and `Connect`.

- [ ] **Step 1: Write the failing unit tests** in `substrate/host_test.go`. `hostOf` passes the API extensions `storage`, `network` and `network_state` to `AsRemote`. A helper `networks(node *fake.Node) *sync.Map` serves `/1.0/networks` and each `/1.0/networks/<name>/state` from a map of name to address.
  - `TestFreeSubnetPassesOverANetworkThatIsGone`: the list has `a` at `10.171.0.1` with netmask `24`, and `tap1`, whose state answers 404. `FreeSubnet` is `10.171.1.0/24` with no error.
  - `TestClaimSubnetTakesTheNextOne`: `create` fails the first time and adds a network at `10.171.0.1` as it does. The subnets it was called with are `10.171.0.0/24`, then `10.171.1.0/24`, and `ClaimSubnet` returns nil.
  - `TestClaimSubnetReturnsAnotherFailure`: `create` fails and no network appears. It is called once and `ClaimSubnet` returns its error.
- [ ] **Step 2: Write the failing system test** in `test/system/env_test.go`:

```go
// TestEnvCreateAtOnceTakesTwoSubnets creates two environments in the same instant, which find the same subnet free.
func TestEnvCreateAtOnceTakesTwoSubnets(t *testing.T) {
	h := host(t)
	s := settings(t)
	names := []string{name(t), name(t)}
	made := make([]*env.Env, 2)
	errs := make([]error, 2)

	var wg sync.WaitGroup

	for i, n := range names {
		wg.Go(func() {
			made[i], errs[i] = env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: s})
		})
	}

	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("Create %s beside another: %v", names[i], err)
		}
	}

	if made[0].Subnet == made[1].Subnet {
		t.Fatalf("both environments are on %s", made[0].Subnet)
	}

	for i, n := range names {
		recorded := projectConfig(t, n)["user.virga.subnet"]
		if recorded != made[i].Subnet.String() {
			t.Fatalf("the project of %s records the subnet %s, its bridge is on %s", n, recorded, made[i].Subnet)
		}
	}
}
```

- [ ] **Step 3: See them fail.** `go test ./substrate/` doesn't compile for want of `ClaimSubnet`. `just system env -run TestEnvCreateAtOnceTakesTwoSubnets` fails with `Address already in use`.
- [ ] **Step 4: Implement.** `FreeSubnet` skips a network whose state answers 404. `ClaimSubnet` tells the two failures apart without reading Incus's error text: after a failed `create` it asks `FreeSubnet` again, and the same answer means the failure had another cause.

```go
	for {
		err = create(subnet)
		if err == nil {
			return nil
		}

		next, freeErr := h.FreeSubnet()
		if freeErr != nil {
			return errors.Join(err, freeErr)
		}

		if next == subnet {
			return err
		}

		subnet = next
	}
```

  `Create` still calls `FreeSubnet` before the project, whose keys hold the subnet from the start. `build` takes the host and creates the bridge through `h.ClaimSubnet(e.createBridge)`, with `func (e *Env) createBridge(subnet netip.Prefix) error`, which first sets `keySubnet` on the project and `e.Subnet` when the subnet is another one.
- [ ] **Step 5: The three tests that make a bridge themselves,** `TestHostProjectAndBridge`, `TestHostMachineLifecycle` and `TestInstallFromMedia`, make it through `ClaimSubnet` and keep the subnet it ended on. Their checks don't change.
- [ ] **Step 6: Run.** `go test ./substrate/ ./env/` passes. `just system env -run 'TestEnvCreate(AtOnce|Cleans|Leaves|Open)'` passes three times in a row. `just system host` passes. Afterwards `incus project list virga: -f csv -c n` lists no `virga-sys-<hex>`.
- [ ] **Step 7: Write the failing test of `List`** in `env/list_test.go`, `TestListPassesOverAnEnvironmentThatIsGone`. The node's `/1.0/projects` has `virga-a` and `virga-b`, both with `user.virga.owned` `true`. `/1.0/projects/virga-a` answers 404 with `Project not found`, `/1.0/projects/virga-b` answers with its release and subnet, and no profile exists. `List` gives `b` alone, with that release and subnet and no error. A second case, `TestListReturnsAnotherFailure`: `virga-a` answers 500, and `List` returns an error that names `virga-a`. `go test ./env/` fails in the first with `project virga-a: Project not found`.
- [ ] **Step 8: `List` passes over a project whose `Keys` answer 404,** told by `api.StatusErrorCheck(err, http.StatusNotFound)`. The read of the lock needs nothing: `lockHolder` takes a missing profile as a free lock, and Incus answers 404 for a profile of a missing project too. Both tests pass.
- [ ] **Step 9: `just check`, `just test`, then four commits,** `internal/fake` in the first: `substrate: Claim another subnet when a network took the first`, `env: Create the bridge on a subnet no other create took`, `env: List past an environment that is deleted meanwhile`, `tests: Create two environments in the same instant`.

### Task 3: The places

**Files:**
- Create: `test/suite/place.go`, `test/suite/place_test.go`

**Interfaces:**
- Produces, for Task 4:
  - `func envs() (int, error)`: `VIRGA_SYSTEM_ENVS`, 1 when unset or empty. Anything but a whole number from 1 up is an error that names the variable and the value.
  - `type place struct { number int; locks []*os.File }`, and `func (p *place) release() error`, which only the unit tests call. A process's exit frees its place.
  - `type claim struct { dir string; envs int; alone bool; holder string; giveUp time.Time; waiting func(string) }`
  - `func (c claim) take() (*place, error)`: the lowest free place of 1 to `envs`. With `alone`, place 1 once nobody holds any. `giveUp`'s zero value waits forever. `waiting` is called once, when the first try found none.
  - `func (c claim) idle(number int) (*place, error)`: that place's lock when nobody holds it, nil when somebody does. It doesn't wait and leaves `host.lock` alone, since its caller has a place already.
  - `var placePoll = time.Second`

The locks are `flock` on files in `dir`, as `claimKept` takes one today:

| File | Held by a process with a place | Held with `alone` |
|---|---|---|
| `host.lock` | shared | exclusive |
| `place-<n>.lock` | exclusive, on its own | exclusive, on place 1's |

A try takes `host.lock` first and gives it back when no place is free, so a process that waits keeps nobody out. After it has the place it writes `holder`, such as `cluster/remove (pid 4711)`, to the place's file. All locks are tried without blocking, every `placePoll`.

- [ ] **Step 1: Write the failing tests.** Each uses `t.TempDir()` and a `placePoll` of 5 ms. Two claims in one process conflict, since `flock` belongs to the open file.
  - `TestEnvs`: `""` is 1, `"1"` is 1, `"3"` is 3. `"0"`, `"-1"`, `"two"` and `"2 "` are errors with `VIRGA_SYSTEM_ENVS` in them.
  - `TestTakePlaceGivesTheLowestFree`: with 2 the first gets 1 and the second 2. With the first released the third gets 1.
  - `TestTakePlaceWaits`: with 1 held by `cluster/remove (pid 1)`, a second `take` calls `waiting` once with `waiting for an environment, 1 of 1 in use: cluster/remove (pid 1)`, and gets place 1 after the release.
  - `TestTakePlaceGivesUp`: with 1 held and `giveUp` 50 ms away the error is `no environment came free, 1 of 1 in use: cluster/remove (pid 1). VIRGA_SYSTEM_ENVS sets how many the tests use at once`.
  - `TestTakePlaceOfTwoSettings`: places 1 and 2 are taken with `envs` 2, then place 2 is released. A claim with `envs` 1 still gives up, and one with `envs` 2 gets place 2.
  - `TestTakePlaceAlone`: with place 2 of 2 held, `alone` gives up. Released, it gets place 1, and a claim with `envs` 2 gives up until it is released.
  - `TestIdlePlace`: `idle(2)` is nil while place 2 is held. Released, it gives the place, and a `take` with `envs` 2 and place 1 held gives up until `idle`'s is released.
- [ ] **Step 2: See them fail,** `go test ./test/suite/`, for want of the names.
- [ ] **Step 3: Implement `place.go`,** and see them pass, also with `-race -count=20`.
- [ ] **Step 4: `just check`, `just test`, then commit** `tests: Give the system tests numbered places on the host`.

### Task 4: The suite's helpers in a package, on the places

`test/system` stays one package in this task, so the change of the helpers can be reviewed apart from the move of the files.

**Files:**
- Create: `test/suite/suite.go`, `kept.go`, `command.go`, `source.go`, `cluster.go`
- Modify: every file of `test/system`
- Delete: `test/system/kept_test.go`

**Interfaces:**
- Consumes: `claim`, `envs`, `place` from Task 3, `ClaimSubnet` from Task 2.
- Produces: the helpers that more than one package of Task 6 uses, exported under the name they have with a capital first letter. Bodies move unchanged but for what Steps 1 to 4 say. Those with another name or a new meaning:

| Today | In `test/suite` |
|---|---|
| `TestMain`'s body | `func Main(m *testing.M, detached *virga.Setup)` |
| `testRelease`, `takenPair` | `Release`, `Pair` |
| `runSteps`, `step` | `RunSteps`, `Step{Name, Run}` |
| `onEnv{name, setup}`, `kept` | `OnEnv{Name, Setup}` with its methods exported, `Kept` |
| `recorder{out, failed}`, `recording`, `printed` | `Recorder{Out, Failed}`, `Recording`, `Printed` |
| `keptName` | `func KeptPlace(name string) (int, bool)`: the place whose kept environment has that name |
| `claimKept`, `deleteKept`, `wholeSuite`, `given` | gone |
| | `func Alone(t *testing.T)`: the whole host for this process |

- [ ] **Step 1: `Main`.** In this order: in a detached process it runs `virga.Run(*detached)`, or with a nil `detached` prints `this package's tests start no detached run, give suite.Main its setup` and exits 1. Otherwise it sets `XDG_STATE_HOME` to `$TMPDIR/virga-system/state/0`, for a test that needs no environment, runs the tests, and stops the kept environment's machines when they passed and one of them used it, as today. A detached process keeps the `XDG_STATE_HOME` it inherited.
- [ ] **Step 2: Taking the place.** `Name`, `KeptAt` and `Alone` take the process's place the first time one of them is called, and fail the test when they can't, or when `Main` didn't run. The claim's `dir` is `$TMPDIR/virga-system`. Its `holder` is the package's path under `test/system` and the pid, the path from `debug.ReadBuildInfo().Path`, which is the import path with `.test`. Its `giveUp` is halfway to `t.Deadline()`, none without a deadline. Its `waiting` goes to `t.Log`. With the place taken it sets `XDG_STATE_HOME` to `$TMPDIR/virga-system/state/<place>` and stops what a failed run left: for each kept environment on the host, by the names `h.Projects()` gives, it takes that place's lock with `idle`, its own place aside, calls today's `stopKept` for it, and releases the lock. A place somebody holds is left alone.
- [ ] **Step 3: `KeptAt` and `Kept`** use the kept environment of the process's place, `sys-kept` for 1 and `sys-kept-<n>` for the others. The rest of `keptAt` moves as it is.
- [ ] **Step 4: `TestCIClean`** starts with `suite.Alone(t)`. It skips over any environment that `KeptPlace` doesn't know, then deletes every one it knows, where it deleted `sys-kept` alone. Nothing else in it changes.
- [ ] **Step 5: Tests** in `test/suite/suite_test.go`: `TestKeptPlace`: `sys-kept` is 1, `sys-kept-2` is 2 and `sys-kept-12` is 12. `sys-kept-`, `sys-kept-1`, `sys-kept-02`, `sys-kept-x`, `sys-kept2` and `sys-1a2b3c4d` are none.
- [ ] **Step 6: Run, on the workstation.**

```bash
just system host
just system layer -run 'TestLayer(OutsideItsSource|Restore)'
incus list virga: --project virga-sys-kept -f csv -c s | sort -u    # STOPPED, the run passed
go run ./cmd/virga env start sys-kept                               # as a failed run leaves it
just system host
incus list virga: --project virga-sys-kept -f csv -c s | sort -u    # STOPPED, the place's next process stopped them
VIRGA_SYSTEM_ENVS=two just system host                              # fails, naming the variable and the value
just system ci                                                      # PASS, and no virga-sys-kept is left
```

- [ ] **Step 7: No check is lost.**

```bash
texts() { git grep -hoE '\.(Fatal|Error|Skip)f?\("([^"\\]|\\.)*"' "$1" -- test/system test/suite | sort; }
diff <(texts main) <(texts HEAD)
```

  Expected: the lines of Task 2's new test, of `place_test.go`, `suite_test.go` and the claim. A line only on the left is a lost check, unless its text alone changed as this task says. Run it again after Task 6.
- [ ] **Step 8: `just check`, `just test`, then commit** `tests: Move what the system tests share to test/suite`.

### Task 5: The log streams, and the summary reads the events

**Files:**
- Create: `test/ci/log.go`, `log_test.go`, `events.go`, `events_test.go`
- Modify: `test/ci/main.go` (`log`, `summary`, `clean`'s help), `test/ci/ci.go` (`summary`)

**Interfaces:**
- Produces:
  - `test/ci log --events <file>`: reads `go test -json` from stdin, prints lines, keeps the raw input in the file, whose directory it makes. Its last line is `events: <file>`.
  - `test/ci summary [<file>]`: today's summary, and what the events say. Without a file, or with one that doesn't exist, it prints today's and a line on stderr.
  - `func logEvents(r io.Reader, raw, w io.Writer) error`
  - `func readRun(r io.Reader) (testRun, error)`, with `type testRun struct { from, to time.Time; packages []packageRun; passed int; failed, skipped []string }` and `type packageRun struct { name, result string; took time.Duration }`. Only top-level tests count.

- [ ] **Step 1: Write the failing tests of `logEvents`.** The package is its path under `hosaka.cc/virga/test/system/`, and the whole import path elsewhere.
  - `TestLogPutsThePackageBeforeEachLine`: the events of two packages, taking turns, give `[cluster/remove] === RUN   TestClusterRemoveByHand` and `[host] ok  \t…`, in the order they came. The raw copy equals the input byte for byte.
  - `TestLogJoinsALineThatCameInPieces`: `half` from `host`, a whole line from `update`, then ` line\n` from `host` give `[update] …` and `[host] half line`. What a package leaves without a newline is printed when its `pass`, `fail` or `skip` event comes, or at the end.
  - `TestLogPrintsABuildFailure`: a `build-output` event has `ImportPath` and no `Package`, `hosaka.cc/virga/test/system/host [hosaka.cc/virga/test/system/host.test]`. Its line begins `[host] `.
  - `TestLogPrintsWhatIsNoEvent`: a line that isn't JSON comes out as it is.
  - `TestLogTakesALongLine`: an output of 1 MiB comes out whole. `bufio.Scanner`'s default stops at 64 KiB, so read with `bufio.Reader`.
  - `TestLogGoesOnWhenItCantKeepTheEvents`: a `raw` that fails on its first write. Every line is still printed, and the error comes at the end.
- [ ] **Step 2: Write the failing tests of the summary.**
  - `TestReadRun`: a `pass`, a `fail` and a package with no end, which is `unfinished`. A subtest's failure adds no name. The times are the first and the last event's.
  - `TestSummaryOfARun`, with `VIRGA_SYSTEM_ENVS` 2, has these lines after today's:

```
- Environments at once: 2
- Ran: 2026-12-25T03:00:00Z to 2026-12-25T03:40:28Z, 2428 s
- Tests: 35 passed, 0 failed, 1 skipped
- Skipped: install/node TestInstallDetectsSecureBoot

| Package | Result | Seconds |
|---|---|---|
| update | pass | 738 |
```

  A `- Failed:` line has the same form. The packages are in the order they started.
- [ ] **Step 3: See them fail, implement, see them pass.** `log` ignores the command's context and reads to the end of its input: `main` already catches SIGINT, so Ctrl-C ends the tests and the formatter prints what they still say. It exits 0 at the end whatever the tests did, since `pipefail` carries `go test`'s own code, and 1 when it couldn't keep the events.
- [ ] **Step 4: Try it on a real stream.** `go test -json ./test/pick/ | go run ./test/ci log --events "$TMPDIR/e.json"`, then `go run ./test/ci summary "$TMPDIR/e.json"`.
- [ ] **Step 5: `just check`, `just test`, then commit** `ci: Stream the tests' events as a log, and summarize them`.

### Task 6: An area is a directory

**Files:**
- Move: every file of `test/system` into the packages of "What was measured", without the area in its name: `cluster_power_test.go` becomes `cluster/power/power_test.go`. `testdata/remove.sh` goes to `cluster/remove/testdata/`.
- Create: a `main_test.go` with `TestMain` in each of the 14 packages
- Modify: `justfile`, `test/lint/system-test-names.sh`

**Interfaces:**
- Consumes: `suite.Main`, `test/ci log`.
- Produces: `just system [<area>...] [<go test's arguments>]`, and the events in `$TMPDIR/virga-system/events/<time>-<pid>.json`.

- [ ] **Step 1: Move the files** with `git mv`. `cluster_remove_test.go` splits: `TestClusterRemoveAndRejoin` with `removeTest` goes to `cluster/rejoin`, the other three with `person` and `awaitPause` to `cluster/remove`. `env_test.go` and `env_lock_test.go` both go to `env/create`. Each `TestMain` is `suite.Main(m, nil)`, but `update`'s, which passes `updateSetup(topology.Reference(), &hooked.Log{})`. `TestLayerStaleAndReused` edits `test/system/layer/restore/stale_test.go` as its second file, the path of itself as today. Each file keeps `//go:build system`.
- [ ] **Step 2: Commit the move** once `just check` and `just test` pass and Task 4 Step 7's `diff` shows nothing new: `tests: Give each area of the system tests its directory`. The old recipe still runs it.
- [ ] **Step 3: The lint.** `test/lint/system-test-names.sh` looks at `test/system/*_test.go`, which in git's pathspec reaches every directory below. A test's area is the third part of its path. It is an error when a file sits in `test/system` itself or in a directory `system_areas` doesn't name, and when a test isn't `Test<Area><What>` for the area of its directory. `TestMain` is exempt. Its closing line is `A system test is Test<Area><What> in test/system/<area>/, the areas are: …`. Try it with a `TestLayerX` in `cluster/remove`, a file in `test/system` and one in `test/system/nope`, and see each named.
- [ ] **Step 4: The recipe.** The body below was run with a stub for `go`. `system_order` sits under `system_areas`:

```just
# The packages by the time they take, longest first. One that isn't here runs after them.
system_order := "update layer/rebuild cluster/remove cluster/rejoin layer/restore install/node cluster/bootstrap adapter env/cli cluster/power install/media env/create"
```

```bash
set -euo pipefail
areas=()
while [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; do
  case " {{ system_areas }} " in
    *" ${1// /,} "*) areas+=("$1") ;;
    *) echo "no area $1, only: {{ system_areas }}" >&2; exit 2 ;;
  esac
  shift
done
prev=
for arg; do
  if [[ " {{ system_areas }} " == *" ${arg// /,} "* ]]; then
    echo "$arg is an area, and areas come first: just system <area>... [go test's arguments]" >&2; exit 2
  fi
  if [[ $arg != -* && ! $prev =~ ^--?(test\.)?(run|skip|list|count|timeout)$ ]]; then
    echo "go test would take $arg for a package. Write a flag's value as -flag=value, -shuffle=on for one" >&2; exit 2
  fi
  prev=$arg
done
envs=${VIRGA_SYSTEM_ENVS:-1}
if ! [[ $envs =~ ^[1-9][0-9]*$ ]]; then
  echo "VIRGA_SYSTEM_ENVS is $envs, want how many environments the tests use at once, 1 or more" >&2; exit 2
fi
if [ ${#areas[@]} -eq 0 ]; then areas=({{ system_areas }}); fi
# go test starts packages in the order given, and one given twice once.
packages=() ci=()
for package in {{ system_order }}; do
  if [[ " ${areas[*]} " == *" ${package%%/*} "* ]]; then packages+=("./test/system/$package"); fi
done
for area in "${areas[@]}"; do
  if [ "$area" = ci ]; then ci=(./test/system/ci/...); else packages+=("./test/system/$area/..."); fi
done
tests() { CGO_ENABLED=0 go test -json -tags system -count=1 -p "$envs" -timeout 60m "$@"; }
{
  failed=0
  if [ ${#ci[@]} -gt 0 ]; then tests "$@" "${ci[@]}" || failed=1; fi
  if [ ${#packages[@]} -gt 0 ]; then tests "$@" "${packages[@]}" || failed=1; fi
  exit $failed
} | go run ./test/ci log --events "${TMPDIR:-/tmp}/virga-system/events/$(date +%Y%m%d-%H%M%S)-$$.json"
```

- [ ] **Step 5: Check it without a cluster.**
  - `just system -list '.*' | grep -oE '\] Test[A-Za-z]+$' | sort -u | wc -l` prints 36.
  - Each exits 2 before a test starts: `just system nosuch`, `just system -run host`, `just system -v layers`, `VIRGA_SYSTEM_ENVS=0 just system host`.
  - `just system host -run TestHostPoolIsBtrfs` runs one test.
- [ ] **Step 6: Check it at 2, on the workstation.** This is the first run at 2, so through `guarded.sh`, and keep its samples. `VIRGA_SYSTEM_ENVS=2 bash guarded.sh samples.txt just system env install -run 'TestEnvCLI|TestInstallOneNode'` streams both packages' lines, mixed, while they run, and `incus project list virga: -f csv -c n` shows two `virga-sys-<hex>`. Run it once more and send its process group SIGINT in the installs, which is what Ctrl-C does: the formatter prints each package's end and `events: …`, and `VIRGA_SYSTEM_ENVS=1 just system host` afterwards starts at once. Delete the two environments the interrupt left with `go run ./cmd/virga env delete`.
- [ ] **Step 7: Check that place 2 is stopped for a run at 1.**

```bash
VIRGA_SYSTEM_ENVS=2 bash guarded.sh samples.txt just system layer cluster -run 'TestLayerRestore|TestClusterPowerOffAndOn'
go run ./cmd/virga env start sys-kept-2                               # as a run that failed in place 2 leaves it
just system host
incus list virga: --project virga-sys-kept-2 -f csv -c s | sort -u    # STOPPED
```

- [ ] **Step 8: Check a plain `go test`.** `VIRGA_SYSTEM_ENVS=1 CGO_ENABLED=0 go test -v -tags system -count=1 -p 4 -timeout 60m ./test/system/host/ ./test/system/env/... -run 'TestHost|TestEnvLock'` passes, and the log of one package has `waiting for an environment, 1 of 1 in use: `.
- [ ] **Step 9: `just check`, `just test`, then commit** `tools: Run the system tests by package, in more than one environment`.

### Task 7: The workflows

**Files:**
- Modify: `.forgejo/actions/system/action.yml`, `.forgejo/workflows/full-run.yml`, `nightly.yml`, `test-release.yml`

- [ ] **Step 1: The action** gets the input `envs`, "How many environments the tests use at once, the runner's VIRGA_SYSTEM_ENVS", default `""`. "System tests" sets `VIRGA_SYSTEM_ENVS: ${{ inputs.envs }}` in its `env` and its `run` is `just system`. After it:
  - "Keep the run's events", `if: always() && steps.taken.outputs.skip != 'true'`, copies `${TMPDIR:-/tmp}/virga-system/events` to `artifact/events` where it exists. It stands in for `artifact/system.log`.
  - "Keep the runs' logs" stays on `failure()`. It copies `state` as today, which now has a directory for each place.
  - "Summarize the run", `if: always() && steps.taken.outputs.release != '' && steps.taken.outputs.skip != 'true'`, gets `VIRGA_SYSTEM_ENVS` too and runs `go run ./test/ci summary artifact/events/*.json | tee artifact/summary.md`. `clean` has emptied the directory before the run, so there is one file.
  - "Keep the run's output" uploads the artifact `system-tests` under the condition of the events' step.
- [ ] **Step 2: The workflows.** `full-run.yml` and `nightly.yml` pass `envs: ${{ vars.VIRGA_SYSTEM_ENVS }}`. `test-release.yml` gets an input `envs`, a string that isn't required, "Environments the tests use at once. Empty for the runner's VIRGA_SYSTEM_ENVS.", and passes `envs: ${{ inputs.envs || vars.VIRGA_SYSTEM_ENVS }}`. Their `timeout-minutes` stays 170.
- [ ] **Step 3: `just check`, and the pre-commit hook's lint of the workflows, then commit** `ci: Run the system tests in as many environments as the runner is set to`.

### Task 8: The docs

**Files:**
- Modify: `docs/TESTING.md`, `docs/SPEC.md` sections 3.3, 4.2, 8.1, 10.2 and 13

- [ ] **Step 1: `docs/TESTING.md`.**
  - "Running them": `VIRGA_SYSTEM_ENVS` in the table of variables and a bullet of its own: what a place is, that a second run waits for one and no longer fails, and that 1 is the default because an environment takes 12 GiB. `just system cluster layer`. A run with `-run` and no area builds every package, so name the areas too. `-failfast` starts no further package. `-timeout`, decision 5. The `go test` line for a run without `just`, with `-p` and `-timeout`. Models are recorded at 1, so their addresses don't change from run to run.
  - "What a branch runs": `kept_test.go` and `main_test.go` are gone, and a change to `test/suite` touches every area.
  - "The kept environment": one for each place, its name, who deletes it now, decisions 4 and 9. The state directory and the events' path.
  - "Writing a system test": the area's directory, its `TestMain`, `suite.KeptAt` and `suite.Name`, and the example with them. A new package goes into `system_order` when it takes minutes.
  - The table of the areas gets the packages. Its minutes wait for Task 9.
- [ ] **Step 2: `docs/SPEC.md`.**
  - 3.3: the rows for memory, CPUs and the pool say what each environment at once needs: 12 GiB, the CPUs, and the ceiling of its kept environment and of the test's own on the pool, 162 GiB each, thin. The row on time has 60 minutes for a package. The variable joins "The host's settings are the repository's Actions variables". The figures of a run wait for Task 10.
  - 4.2: the paragraph on `just system`.
  - 8.1: two creates in the same instant can find the same /24 free. Incus refuses the second bridge, and that create takes the next one.
  - 10.2: the bullets of "Areas and the kept environment", and in "In CI" the commands `log` and `summary`, the artifact, the setting and Test release's `envs`.
  - 13: "Two environments at once" goes. One comes, decision 7's double download. "Layers shared between the tests of one run" and "One restore for a test on the kept environment" stay, with `keptAt`'s new name.
- [ ] **Step 3: No stale name is left.** `grep -nE 'keptAt|kept_test|main_test|system\.log|150 minutes' docs/TESTING.md docs/SPEC.md` prints only what records an earlier phase in section 14.
- [ ] **Step 4: `just check`, then commit** `docs: Describe the system tests in more than one environment`.

### Task 9: The proof on the workstation

These are the workstation's numbers: each area alone, since a branch runs its areas there, and one full run at 2, before anything goes to the runner.

- [ ] **Step 1: The remote holds no environment but kept ones,** `incus project list virga: -f csv -c n`. Otherwise stop and say which.
- [ ] **Step 2: Each area alone at 1,** its layers current. `just system cluster -run TestClusterPowerOffAndOn` first builds `sys-kept`. Then `host`, `env`, `install`, `layer`, `cluster`, `update`, `adapter`, each in its own `just system <area>`, `ci` last. About 75 minutes. Keep each run's `test/ci summary`.
- [ ] **Step 3: The split areas alone at 2,** `env`, `install`, `layer`, `cluster` with `VIRGA_SYSTEM_ENVS=2` through `guarded.sh`, after `just system layer cluster -run 'TestLayerRestore|TestClusterPowerOffAndOn'` at 2 has built both kept environments. About 30 minutes.
- [ ] **Step 4:** Expected in both: every test passes, `TestInstallDetectsSecureBoot` skips where `VIRGA_SECUREBOOT` isn't true, and `layer clustered: building` appears twice in `layer`, once in `update` and `adapter`, and nowhere else.
- [ ] **Step 5: A full run at 2,** `VIRGA_SYSTEM_ENVS=2 bash guarded.sh samples-workstation-2.txt just system`. It is the first time `host` and `env/create` run beside the other areas, and the first time `ci` goes ahead of them. About 40 minutes. Expected: 36 tests, all passed but the skip of Step 4, `ci` ended before any other package starts, and `layer clustered: building` 4 times for the tests and once for each place that ran a test on its kept environment. Afterwards the remote holds no environment but `sys-kept` and `sys-kept-2`, and their machines are stopped. Keep its `test/ci summary` and what `eval.sh` gives for Task 10's table. A failure stops here and doesn't go to the runner.
- [ ] **Step 6:** TESTING.md's table gets the times at 1 and at 2. Commit `docs: Give the areas' times in one and in two environments`.

### Task 10: The measurements on the runner

These are the runner's numbers: the full runs, the CPUs and the memory. It has 12 CPUs and 64 GiB. A branch gets a run there through Test release, which checks out the branch with its action, its recipe and its tests. The old layout's run at 1 on those 12 CPUs is the second Full run of `e92eb2a`. The first ended after 33 minutes when the runner was restarted.

- [ ] **Step 1: The baseline.** The times of the second Full run of `e92eb2a` come from its log, each test's `--- PASS` line, summed by the packages of "What was measured". Its log and its samples were taken from the runner while it ran. The samples start 12 minutes after its tests did, and the table says so.
- [ ] **Step 2: Ask the user,** in one message, for the push of `parallel-system-tests`, for the sampler over ssh during each run, and for the start of Test release on the branch with `envs` 1, then 2, then what Step 4 allows, `release` empty. The number is the run's input, no variable changes. Forgejo's form lists the inputs `main` has, so until the merge the run is started with `fj actions dispatch test-release.yml parallel-system-tests -I envs=2`. The nightly starts at 21:15 UTC and waits for a run or goes ahead of one.
- [ ] **Step 3: The run at 1,** then the run at 2. Each has to pass with 36 tests, the skip of Task 9 aside. `layer clustered: building` is in the log 4 times for the tests, and once for each place that ran a test on its kept environment. After each, copy the events from `/tmp/virga-system/events/` on the runner, which the next run's `clean` deletes, and run `test/ci summary` and `eval.sh`. A test that fails only at 2 is a finding about the tests or the engine: stop, and report it with its log.
- [ ] **Step 4: The run at 3, then at 4, and no further.** Go from n to n + 1 when the run at n left the CPUs idle for more than half of their time, and its peak of memory in use, divided by n and times n + 1, is at most 60 GiB of the 62 the runner can use. That is a peak of 40 GiB at 2 and of 45 GiB at 3. Otherwise write down which of the two held it back.
- [ ] **Step 5: The table,** in section 14's entry under **Proven by**, one for everything:

| | Areas at 1, workstation | Areas at 2, workstation | Full at 2, workstation | Old layout at 1, runner | Full at 1, runner | at 2 | at 3 | at 4 |
|---|---|---|---|---|---|---|---|---|
| each package, seconds, with its area's sum | | | | | | | | |
| the whole run | | | | | | | | |
| times faster than the branch at 1 | | | | | | | | |
| CPU idle | | | | | | | | |
| samples busy at 80% or above, of all | | | | | | | | |
| I/O wait, mean and most | | | | | | | | |
| memory in use at the peak | | | | | | | | |
| pool in use at the peak | | | | | | | | |

  The workstation's pool holds other things too, so its row there is the growth over the run. Under it: the commit, the releases, both machines' CPUs and memory, how often `installed` and `clustered` were built in each run, and one sentence on what bounds the run at the highest setting. A package that takes longer at 2 than at 1 shows what the environments cost each other. The old layout beside the branch at 1 shows what the split itself costs.
- [ ] **Step 6: Section 3.3 gets what an environment at once needs, from the table,** in place of the configured sizes: memory at the peak at 2 less that at 1, the CPUs at which the run got no slower, and the pool. Its bullet "A run takes longer than on hardware" gets the new times. If the measured times give another order than `system_order`, change it.
- [ ] **Step 7: Give the user the table** and a value for the runner's `VIRGA_SYSTEM_ENVS`, which is set for the first time then. The value and the runner's new size are theirs.
- [ ] **Step 8: `just check`, then commit** `docs: Give phase 9e's runs and what an environment needs of a runner`.
