# Virga Starts from a Running Cluster Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga init --cluster <remote>` writes a `virga/` directory whose topology is read from a running cluster, without its secrets, and `virga status` compares a topology with its cluster in everything but `hardware`.

**Architecture:** Each of the modules cluster, linstor and incusos exports a plain function that gives its part of a topology from a model, beside the code that reads its section. A new internal package, `internal/intake`, calls them, reads each node's `hardware` through `incusos.ReadHardware`, builds the topology, and writes the file with its comments and the report. The comparison is two checks, `cluster.described` and `linstor.described`, and lines that a module declares through the optional interface `module.Differ`. linstor's part of a join gets one gate, which is independent of the import.

**Tech Stack:** Go, the Incus client `github.com/lxc/incus/v7`, IncusOS's API and seed types, `go.yaml.in/yaml/v4` with its `Node` type for the comments, `cobra`, `just` for checks and tests.

**Spec:** `docs/superpowers/specs/2026-12-29-phase-12-a-running-cluster-design.md`, section "Phase 12d: Virga starts from a running cluster". Every refusal, check text, line text and comment that the section quotes is used as it is written there. Where this plan and the section differ, the section holds.

## Global Constraints

- `AGENTS.md` and `CONTRIBUTING.md` hold for every task. One commit for each package where it can be, `<package>: Change XYZ`, `docs:`, `tests:`. Every commit passes `just check && just test` by itself.
- Code comments are one line. A doc comment of an exported name in a package that module authors import is documentation: as long as its reader needs, wrapped at 80 columns with a tab counted as 8, in plain simple English. No comment tells history.
- Documents under `docs/` and `README.md` are plain simple English with no semicolons, written with the `/simple-english` skill.
- Test first for every change of behaviour: the failing case, then the code.
- No implementer runs a system test, an example's scenario, an `incus` command or anything with `--cluster`. `just check`, `just test` and `go test` are theirs. The runs on a virtual cluster are in Task 15 and are the controller's.
- Nothing under `test/models/` changes. A test that needs a field that the recorded models lack sets it on the loaded model.
- No secret is printed or written to a file, a model, a record or Virga's log. No answer of the hardware read goes into the log or into the text of an error. No test fixture holds a value that looks like a real key. Use `secret-value-1` and the like, and assert that the output and the file don't contain it.
- The import changes nothing on the cluster. Its reads are GET requests alone.
- No new dependency. Contributions stay compatible with Apache 2.0.
- `cluster.Healthy` and `PoolSources` keep their behaviour and their texts. `cluster/checks_test.go` passes unchanged but for new tests.
- Only the user makes a release, and nobody tags.
- The names of this plan's packages, types and functions are this plan's. A task may pick a better one and then says so in its report, so that the later tasks' briefs follow.

## Review Focus

1. **A secret in a map and not in a struct field.** The provider's `config` is a map, so `token` and `server_token` are keys and no reflection over fields finds them. A person expects them left out and named as every other secret. Task 3 pins both keys.
2. **A member with a pool on drives where another member has it in `local`, and one drive count that differs.** A person expects `in_local` for the first and a refusal with the nodes and their numbers for the second, and no panic on a pool that one member lacks. Task 5 pins each.
3. **A topology of today, written by hand for a real cluster, on the first `virga status` after the upgrade.** It names hosts where Incus lists IP addresses, or one IPv6 address in another spelling. A person expects `cluster.described` to pass. Task 7 pins both.
4. **`virga init --cluster` that refuses or fails after it read the cluster.** A person expects no `virga/` directory and no changed `.gitignore`. Task 12 pins it for a refusal, for a node that wasn't read and for a failed `go mod tidy`.
5. **A repository that git doesn't track, or a working directory under a repository's root.** A person expects the one line that says so, or a report of the roots at and under the working directory alone, and no error. Task 11 pins both.

---

### Task 1: The quota of a volume in the model

**Files:**
- Modify: `incusos/state.go`, `incusos/module.go` where it reads the storage, `incusos/module_test.go`

**Interfaces:**
- Produces: `incusos.Pool.Quotas map[string]int64`, the quota of each volume of the pool in bytes by the volume's name, with `json:"quotas,omitempty"`. A volume without a quota has no entry. `Volumes` stays as it is.

- [ ] **Step 1: Write the failing test** `TestObserveReadsQuotas`: a fake node whose storage answer has the pool `local` with the volumes `data` at a quota of 21474836480 and `incus` at 0 gives `Quotas == map[string]int64{"data": 21474836480}` and `Volumes == []string{"data", "incus"}`.
- [ ] **Step 2: Run** `go test ./incusos -run TestObserveReadsQuotas`. Expected: FAIL.
- [ ] **Step 3: Fill `Quotas`** from the answer that fills `Volumes`. Write the doc comment of the field.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS, and the recorded models load.
- [ ] **Step 5: Commit** `incusos: Keep the quota of each volume in the model`.

### Task 2: What linstor's part needs for its section

**Files:**
- Modify: `linstor/state.go`, `linstor/observe.go`, `linstor/observe_test.go`

**Interfaces:**
- Produces:
  - `linstor.State.PlaceCounts map[string]int`, the place count of each resource group by its name, `json:"place_counts,omitempty"`. A group without one has no entry.
  - `linstor.Satellite.OSPools map[string]string`, the IncusOS pool under each storage pool of the satellite by the storage pool's name, `json:"os_pools,omitempty"`. A diskless storage pool has no entry.

- [ ] **Step 1: Find the two values in the controller's answers** that the observation reads already, the resource groups and the storage pools. For a ZFS storage pool the pool's property names the dataset, and the IncusOS pool is its first part. If an answer that the observation doesn't read yet is needed, say so in the report before you add a request.
- [ ] **Step 2: Write the failing tests** `TestObserveReadsPlaceCounts` and `TestObserveReadsOSPools` on the fake controller of `observe_test.go`: a group `remote` with the place count 2 gives `PlaceCounts["remote"] == 2`, and a storage pool `linstor` on `node-1` over the dataset `linstor/linstor` gives `OSPools["linstor"] == "linstor"`.
- [ ] **Step 3: Run them.** Expected: FAIL.
- [ ] **Step 4: Fill both fields,** with their doc comments.
- [ ] **Step 5: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 6: Commit** `linstor: Keep the place counts and the IncusOS pools in the model`.

### Task 3: The table of the fields and the read of the hardware

**Files:**
- Create: `incusos/fields.go`, `incusos/fields_test.go`, `incusos/hardware.go`, `incusos/hardware_test.go`

**Interfaces:**
- Consumes: `incusos.NodeClient`, `Client.Get`, IncusOS's API types and seed types.
- Produces:

```go
// package incusos

// LeftOut is the value that a secret field has in a topology that virga init
// wrote from a cluster.
const LeftOut = "left-out-by-virga-init"

// Hardware is what ReadHardware returns for one node.
type Hardware struct {
	Seeds   topology.Hardware
	LeftOut []string // the path of each secret field that has LeftOut in Seeds, such as "network.proxy.servers[0].password"
	Outside []string // the path of each value outside hardware that differs from a plain install
}

// skip are the applications that a loaded module adds to a seed itself.
func ReadHardware(ctx context.Context, t *module.Target, c *model.Cluster, node string, skip []string) (Hardware, error)

// LeftOutIn returns the path of each field of h that has the value LeftOut.
func LeftOutIn(h topology.Hardware) []string
```

  - `fields.go` has one table. A row is a path pattern such as `network.interfaces[].wireguard.private_key`, whether the field is secret, whether it is in `hardware` or outside it, and for a field outside it the value after a plain install. A map with secret keys, the provider's `config`, has a row for each key, `provider.config.token` and `provider.config.server_token`.
  - The secret fields are those of the spec's section "The secret fields" and of "What the topology has no place for", by their names in IncusOS's types.

- [ ] **Step 1: Write the failing test** `TestEveryFieldIsInTheTable`. It walks the API types of the network, update, provider, services, logging, security, kernel, power, fallback and storage configuration by reflection, builds each leaf's path from the JSON tags, and fails with the list of the paths that the table lacks. It also fails on a row of the table that no type has.
- [ ] **Step 2: Run it,** and fill the table from its list. Mark the secret fields. For the plain values, use the zero value now, and leave a `// plain value from a virtual node` list in the report for Task 15, which corrects them from a real read.
- [ ] **Step 3: Write the failing tests** of `ReadHardware` in `hardware_test.go`, on a fake node that answers the IncusOS API:
  - `TestReadHardwareTakesTheBootDrive`: `Seeds.Install.Target` has the id and the bus of the drive that the storage state marks as the boot drive, and no other value of `install` is set.
  - `TestReadHardwareLeavesSecretsOut`: a WireGuard `private_key`, a peer's `preshared_key`, a proxy `password`, `wakeonlan_password`, the provider's `token` and `server_token`, NetBird's `setup_key`, Tailscale's `auth_key` and OVN's `tls_client_key`, each set to `secret-value-N`, come back as `LeftOut`, each path is in `Hardware.LeftOut`, and no field of the result holds `secret-value`. A secret field that is empty on the node stays empty and isn't listed.
  - `TestReadHardwareSkipsApplications`: with `skip == []string{"incus-linstor"}` the applications are those of the node without `incus` and `incus-linstor`. With `skip == nil` they have `incus-linstor`.
  - `TestReadHardwareNamesWhatIsOutside`: a syslog address and a blocked kernel module are in `Outside` by their paths. A node of plain values gives an empty `Outside`. The recovery keys are never in it, and a secret value outside `hardware` is named by its path alone.
  - `TestReadHardwareKeepsBondMembersAsMACs`: a bond whose members are MAC addresses comes back with the same members.
  - `TestReadHardwareMarksUnknownProviderKeys`: the provider's `config` has `server_url`, which the table lists as not secret, and `new_key: secret-value-9`, which the table doesn't list. `server_url` comes back as it is, `new_key` comes back as `LeftOut`, and `provider.config.new_key` is in `Hardware.LeftOut`.
  - `TestReadHardwareErrorsQuoteNoAnswer`: a node that answers the network configuration with a body that holds `secret-value-1` and doesn't decode, and a node that answers it and then fails the next request. In both the error names the node and the request's path, and neither the error's text nor anything that the test's log writer got contains `secret-value-1` or another part of a body.
  - `TestLeftOutIn`: finds a mark in a struct field and in the provider's `config`.
- [ ] **Step 4: Run them.** Expected: FAIL.
- [ ] **Step 5: Write `ReadHardware` and `LeftOutIn`.** The read never writes to `c`. For the provider's `config` it writes only the keys that the table lists as not secret, and marks every other key. It decodes the answers itself and builds its errors from the node, the path and the kind of failure, and it uses no helper that logs a body or quotes one in an error. Read `Client.Get` and `decode` in `incusos/client.go` first, and if they quote a body, don't pass their error on.
- [ ] **Step 6: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 7: Commit** `incusos: Read the hardware of a node without its secrets`.

### Task 4: `virga incusos media` refuses a mark

**Files:**
- Modify: `incusos/media.go`, `incusos/media_test.go`, `topology/topology_test.go`

**Interfaces:**
- Consumes: `incusos.LeftOutIn`.

- [ ] **Step 1: Write the failing tests:**
  - `TestMediaRefusesLeftOutFields`: a node with two marks is refused before the release is looked up, with exit code 2 and `node node-1: hardware has 2 fields that virga init left out, <path> and <path>. Put the value in, or remove the field`. For one mark the text is `hardware has 1 field that virga init left out, <path>`.
  - `TestParseAcceptsLeftOutFields` in `topology`: a topology whose node has `private_key: left-out-by-virga-init` parses.
- [ ] **Step 2: Run them.** Expected: the first fails.
- [ ] **Step 3: Add the refusal** to `buildMedia`, beside the refusal of a node without `hardware.install`.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 5: Commit** `incusos: Refuse an install image for a node with a field that was left out`, then `topology: Hold that a field that was left out parses` for the test of `topology`.

### Task 5: The cluster section from a model

**Files:**
- Create: `cluster/intake.go`, `cluster/intake_test.go`

**Interfaces:**
- Consumes: `cluster.From`, `incusos.From`, `incusos.Pool.Quotas` of Task 1.
- Produces:

```go
// package cluster

// Imported is what Import returns.
type Imported struct {
	Pools    []PoolSettings              // the pools of the section, by name
	Drives   map[string][]topology.Drive // the drives that the pools need on each node
	LeftOut  []LeftOutPool               // the pools that the section doesn't get
	Quotas   []string                    // one sentence for each volume, when the quotas differ and local_quota is left out
	Refusals []error
}

type LeftOutPool struct {
	Name, Driver string
	Sources      map[string]string // by member, set only when the sources differ
}

// skip are the names of the Incus pools that another module owns.
func Import(c *model.Cluster, skip []string) Imported

// DriveNames returns the names of count drives of the IncusOS pool.
func DriveNames(pool string, count int) []string
```

- [ ] **Step 1: Write the failing tests** on `test/models/` models that the test changes:
  - `TestImportWritesAPoolOnDrives`: `data/incus` on every member gives the pool `data`, driver `zfs`, drives `[data]`, and on each node a drive `data` with the id of the IncusOS pool's drive without `/dev/disk/by-id/`. A pool of two drives gives `data1` and `data2` in the order of the ids and the pool's type as `layout`. One drive of the type `zfs-raid0` gives no `layout`.
  - `TestImportPutsLocalVolumesInLocal`: `local/data` on `node-2` and `node-3` gives `in_local: [node-2, node-3]`, and `local_quota: 20GiB` when both volumes have 21474836480. With different quotas the key is empty and `Quotas` names each volume.
  - `TestImportLeavesPoolsOut`: Incus's `local`, a pool of `skip` and a pool with the driver `dir` are in `LeftOut` and not in `Pools`. One whose sources differ has `Sources` set, and `Refusals` is empty.
  - `TestImportRefusesAnotherSource`: `pool data has the source tank/incus on node-2. Virga expects data/incus there, for a pool on the node's drives, or local/data, for a volume in the pool local of IncusOS`.
  - `TestImportRefusesUnevenDrives`: two drives on `node-1` and one on `node-2` is refused, and the text names both nodes with their numbers. Another type from node to node is refused the same way.
  - `TestDriveNames`: `("data", 1)` is `[data]`, `("my-data", 2)` is `[mydata1 mydata2]`, `("seed", 1)` is `[seed1]`, and a name of 40 letters with 12 drives gives names of 30 characters at most.
  - `TestImportPassesItsOwnGate`: for each model above that isn't refused, a topology built from the result passes `SettingsOf`.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Write `Import` and `DriveNames`.** Two pools whose drives get the same name: the second pool's drives get the next free number, and the test `TestDriveNamesStayApart` holds it.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 5: Commit** `cluster: Read the section of a topology from a model`.

### Task 6: The linstor section from a model

**Files:**
- Create: `linstor/intake.go`, `linstor/intake_test.go`

**Interfaces:**
- Consumes: `linstor.From`, `PlaceCounts` and `OSPools` of Task 2, `cluster.DriveNames`, `incusos.From`.
- Produces:

```go
// package linstor

// Imported is what Import returns.
type Imported struct {
	Present  bool                        // the cluster has LINSTOR, so main.go loads the module
	Section  *Settings                   // nil when no section is written
	Pools    []string                    // the Incus pools on LINSTOR, for the cluster section to leave out
	Drives   map[string][]topology.Drive // the drives of LINSTOR's IncusOS pool on each node
	Notes    []string                    // what the section can't express, and why no section was written
	Refusals []error
}

func Import(c *model.Cluster) Imported
```

  - If `storage.linstor.controller_connection` is set or a member has the application `incus-linstor`, `Present` is true.

- [ ] **Step 1: Write the failing tests** on `test/models/linstor.json`, with `PlaceCounts` and `OSPools` set by the test:
  - `TestImportWritesTheSection`: `pool`, `drives`, `diskless` for a member without a storage pool, and `place_count`. If `storage_pool`, `os_pool` or `place_count` has the default of `Settings`, it is left out.
  - `TestImportWithoutASection`: one case for each row of the spec's table in "LINSTOR without a section". Two Incus pools on LINSTOR give `Section == nil`, both names in `Pools` and a note that names both and says that the section has to be written by hand and that Virga refuses a join until it is there. No Incus pool with the key set gives the same with its own sentence. The key unset with `incus-linstor` on a member gives `Present`, no section, and a note that LINSTOR isn't set up, without the sentence on a join.
  - `TestImportRefusesUnlistedMembers`: with the key set and a member that LINSTOR doesn't list, the refusal is `Synced`'s sentence, `LINSTOR doesn't list node-2. Run virga linstor setup`.
  - `TestImportNamesWhatItCantExpress`: a second storage pool on a member is in `Notes`, by node and name.
  - `TestImportOnAClusterWithoutLINSTOR`: `Present` is false and everything else is zero.
  - `TestImportPassesItsOwnGate`: a topology built from a written section passes `settingsOf` and its `check`.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Write `Import`.** A controller that wasn't read is an error for Task 10's caller, so return it as a refusal that wraps `errListsUnread` or `errControllerUnread`, and Task 10 turns those two into exit code 1.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 5: Commit** `linstor: Read the section of a topology from a model`.

### Task 7: The checks `described`

**Files:**
- Create: `cluster/described.go`, `cluster/described_test.go`, `linstor/described.go`, `linstor/described_test.go`
- Modify: `cluster/module.go`, `linstor/module.go` for the list of checks

**Interfaces:**
- Produces: `cluster.Described` and `linstor.Described`, each a `model.Check`, listed by their modules as `cluster.described` and `linstor.described`. Neither is part of `cluster.Healthy`, and no operation names them.

- [ ] **Step 1: Write the failing decide tests,** one case for each row of the spec's table of states in "The comparison in `virga status`", with the exact text of the row. Beside them:
  - a member that the topology lacks, a pool whose IncusOS pool has another drive, another type, and a node in `in_local` without the volume
  - `TestDescribedComparesAddresses`: on a model whose incusos part isn't virtual, `10.0.0.11` against `10.0.0.11:8443` passes, `2001:db8::1` against `[2001:0db8:0:0:0:0:0:1]:8443` passes, `node-1.example.org` against any address passes, and `10.0.0.12` against `10.0.0.11:8443` fails. On a virtual model no address fails.
  - `TestDescribedWithoutATopology`: a model with a nil topology passes both.
  - `TestDescribedPassesOverWhatWasntRead`: a pool that wasn't read on a member, and a node with `Unread`, fail nothing.
  - `TestDescribedWontRecover`: each failure is one that `model.WontRecover` marks.
  - for linstor: the pool, the drives, a diskless member either way, the place count, and a topology without the section, which passes.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Write the two checks** and add them to the modules' lists. Compare addresses with `net/netip` after `net.SplitHostPort` with the default port 8443.
- [ ] **Step 4: Run** `just check && just test`. The tests of `cli` that hold the output of `virga status` on recorded models get the two new lines. Expected: PASS.
- [ ] **Step 5: Commit** `cluster: Check that the topology describes the cluster`, then `linstor: Check that the section describes LINSTOR`, then `cmd/virga:` or `cli:` for the changed expectations, each passing by itself. If the order can't pass, put the expectation into the module's commit and say so.

### Task 8: linstor's gate on a join without a section

**Files:**
- Modify: `linstor/join.go`, `linstor/join_test.go`

- [ ] **Step 1: Write the failing decide test** `TestJoinWithoutASection`, with these cases:
  - the key set, no section, a node that isn't a member: the plan has the gate `LINSTOR has a section, for node-4`, and it refuses with `node-4 can't join: storage.linstor.controller_connection is set and the topology has no linstor section, so the join can't register node-4 with LINSTOR. Write the section, and run this again`
  - the key set, no section, a member: no such gate
  - the key unset, no section: no such gate, and the plan is as today
  - the key set, with the section: the plan is as today
- [ ] **Step 2: Run it.** Expected: FAIL.
- [ ] **Step 3: Add the gate** to `BeforeJoin`, in the case `s == nil`. Correct the doc comments that say that the module adds nothing to a join without the section.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 5: Commit** `linstor: Refuse a join without a section while Incus uses the controller`.

### Task 9: The lines of `virga status`

**Files:**
- Modify: `module/status.go`, `module/status_test.go`, `cluster/module.go`, `cluster/described.go`, `incusos/status.go`, `incusos/status_test.go`, `cli/status.go`, `cli/modulestatus.go`, `cli/status_test.go`, `cli/modulestatus_test.go`, `harness/harness.go`

**Interfaces:**
- Produces:

```go
// package module
type Differ interface {
	Differences(c *model.Cluster) []Line
}

// DifferencesOf returns the lines of every module of loaded that is a Differ, in the order of loaded.
func DifferencesOf(loaded []Module, c *model.Cluster) []Line

// package harness
func (c *Cluster) Differences(t testing.TB) []module.Line
```

  - `cluster.Module` and `incusos.Module` are each a `Differ`, with the assertion line.
  - `ReportOf` gets the module itself, so that it can add the module's own differences after its lines. Pick the change of signature that touches the fewest callers and name it in the report.

- [ ] **Step 1: Write the failing tests:**
  - `cluster`: the three quota cases of the spec's table of lines, with the text `the volume local/data on node-2 has a quota of 10GiB, and the topology gives it 20GiB. Only a new volume gets the quota of the topology`, and its two variants for a quota where the key is unset and for none where it is set. If they agree, there is no line.
  - `incusos`: `the topology pins a copy to IncusOS 202612151427, and no member runs it. The members run 202612252003`, and if a member runs the release or `release` is empty, there is no line.
  - `module`: `DifferencesOf` keeps the order of the modules, and a report of a module that is a `Differ` has its differences after its own lines.
  - `cli`: `virga status` prints the lines after an empty line under the checks, with the labels padded, and has no such part without a line. `json` and `yaml` have `lines`, `csv` doesn't change, and the exit code is 0 with a line. `virga incusos status` has the release line after `images server`.
  - `harness`: `Differences` returns the lines. If the observation fails, it fails the test.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Write the interface, the two `Differences`, the output and the harness method.**
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS, and `virga status` on every recorded model without a difference prints what it printed before.
- [ ] **Step 5: Commit** one for each package: `module:`, `cluster:`, `incusos:`, `cli:`, `harness:`.

### Task 10: The topology of a cluster

**Files:**
- Create: `internal/intake/intake.go`, `internal/intake/intake_test.go`, `internal/intake/file.go`, `internal/intake/file_test.go`

**Interfaces:**
- Consumes: `cluster.Import`, `linstor.Import`, `incusos.ReadHardware`, `incusos.LeftOut`.
- Produces:

```go
// package intake

// Result is what Build made of one cluster.
type Result struct {
	Topology *topology.Topology
	Modules  []string // the modules that main.go loads beside incusos and cluster: "linstor", "ovn"
	Report   Report
}

// Report has the parts of the command's output, in the order of the spec's section "The output".
type Report struct {
	Nodes        int
	LeftOut      map[string][]string // by node
	Pools        []string            // the pools of the sections, for the lines on created_by
	LeftOutPools []cluster.LeftOutPool
	Release      string // the one line on the release
	Outside      map[string][]string // by node, and "" for what belongs to no node, such as a physical network
	Notes        []string            // linstor's notes and the quotas
}

// ErrRefused wraps every reason for which the topology can't describe the cluster.
var ErrRefused = errors.New("the topology can't describe this cluster")

// hardware reads one node, and is incusos.ReadHardware bound to a target outside tests.
func Build(ctx context.Context, name string, c *model.Cluster, hardware func(ctx context.Context, node string, skip []string) (incusos.Hardware, error)) (Result, error)

// YAML writes the topology with its comments.
func YAML(r Result) ([]byte, error)
```

- [ ] **Step 1: Write the failing tests of `Build`,** with a `hardware` function of the test:
  - the fields of the spec's table "Where each field comes from": the name, the nodes by name, each `address` without `:8443` and with another port kept, an empty `release`, `domain` and `timezone` of the first node by name, no `virtual`
  - a member that isn't `Online` is refused, and the text names it and says when to run the command again
  - every reason of the two sections is collected into one error that wraps `ErrRefused`, in a fixed order
  - a `hardware` function that fails, and linstor's unread controller, give an error that doesn't wrap `ErrRefused`
  - if `linstor.Import` says `Present`, `Modules` has `linstor`, and if `network.ovn.northbound_connection` is set, it has `ovn`
  - if a linstor section is written, `skip` is `[incus-linstor]`, and otherwise it is empty
  - the release line for one release and for two, with the texts of the spec's section "The release"
  - a `physical` network is in `Outside[""]` by its name
  - the built topology passes `topology.Parse` of its own YAML and `CheckModules`, and a failure there is a refusal
- [ ] **Step 2: Write the failing tests of `YAML`:**
  - each pool of the cluster section and the linstor section has the comment `# created_by: code    # remove the first "#" if the code of this repository creates this pool`
  - a mark has the comment `# virga init left this secret out. Put the value in, or remove the field`, and a WireGuard `private_key` has it with `. Without the field IncusOS makes a new key, which the peers don't know`
  - the file starts with the comment that `virga init` writes today, `topologyComment` of `internal/adapter`
  - `topology.Parse` reads the file back to an equal topology
- [ ] **Step 3: Run them.** Expected: FAIL.
- [ ] **Step 4: Write `Build` and `YAML`.** `YAML` marshals to a `yaml.Node` and sets `LineComment` and `HeadComment` on the nodes.
- [ ] **Step 5: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 6: Commit** `intake: Build a topology from a cluster`.

### Task 11: The report on the root

**Files:**
- Create: `internal/intake/roots.go`, `internal/intake/roots_test.go`

**Interfaces:**
- Produces:

```go
// Root is one root of infrastructure code at or under the working directory.
type Root struct {
	Path        string   // relative to the working directory, "." for itself
	ValueFiles  []string // terraform.tfvars, terraform.tfvars.json, *.auto.tfvars and *.auto.tfvars.json
	Ignored     []string // the files of values in the root that git ignores, by name from the directory listing
	Providers   []string // the source of each required provider
	MemberNames []string // "<file>:<line>" where a resource has a member's name as a literal
	PoolFiles   []string // the files with an incus_storage_pool resource
}

// Roots reads the files that git lists at and under dir. tracked is false when git doesn't track dir.
func Roots(ctx context.Context, dir string, members []string) (roots []Root, tracked bool, err error)
```

- [ ] **Step 1: Write the failing tests,** each on a temporary directory with `git init` and added files:
  - one root with a `modules/a` and a `modules/b` that `module` blocks name with `source = "./modules/a"` and `"../b"` from inside `a`: one root, `.`
  - a second directory with `.tf` files that nothing names: two roots
  - the value files, the providers of `required_providers`, a `target = "node-1"` in a resource, and an `incus_storage_pool` resource in a module, which counts for the root that uses the module
  - an ignored `secrets.auto.tfvars` in a root is in `Ignored` by its name and in no other field. The test makes the file unreadable, mode 0000, so a read of it fails the test. An ignored file that isn't a file of values, `terraform.tfstate` for one, is in no field, and no state file is opened
  - a directory without git: `tracked == false` and no error
  - a working directory under the repository's root: only the files at and under it
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Write `Roots`** with `git ls-files` and the HCL parser that `seam` uses. A file that doesn't parse is named in the root's part and doesn't fail the report.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 5: Commit** `intake: Report what a repository's root needs`.

### Task 12: `virga init --cluster`

**Files:**
- Modify: `internal/adapter/init.go`, `internal/adapter/template/main.go.tmpl`, `internal/adapter/init_test.go`, `cli/adapter.go`, `cli/adapter_test.go`
- Create: `internal/intake/output.go`, `internal/intake/output_test.go`

**Interfaces:**
- Consumes: `intake.Build`, `intake.YAML`, `intake.Roots`, `engine.ForRemote`.
- Produces:
  - `adapter.InitOptions.Topology []byte`, the content of `topology.yaml`, and if it is nil the file is the reference topology, and `adapter.InitOptions.Modules []string`, the modules that `main.go` loads beside incusos and cluster.
  - `func Print(w io.Writer, name, remote string, r Result, roots []Root, tracked bool) error` in `intake`, which writes the seven parts of the spec's section "The output" and leaves an empty part out.

- [ ] **Step 1: Write the failing tests:**
  - `adapter`: with `Modules == []string{"linstor", "ovn"}` the `main.go` imports both and has them in `Modules`, and the directory builds. With `Topology` set, `topology.yaml` is that content.
  - `intake`: `Print` on a full result against a file under `testdata`, and on a result without secrets, without left-out pools and without roots, where those parts are missing. No secret value is in either. With a pool file, the lines on `created_by` name it. The last lines name `virga status --cluster <remote>` and `virga test`.
  - `cli`, on a fake cluster behind `fake.AsRemote`: `virga init --cluster <remote>` creates `virga/` with the topology of the fake and exits 0. A refusal exits 2, a node that wasn't read exits 1, and a failed `go mod tidy` exits 1, and each leaves no `virga/` and an unchanged `.gitignore`. A `virga/` that exists is refused before any request. `--env` is refused. `--name` sets the name, and without it the name is the remote's. The help has the paragraph on `--cluster` with the exit codes.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Write it.** `init` loses `takesNoTarget` for `--cluster` alone. The command observes once with the modules incusos, cluster, linstor and ovn and a nil topology, whatever the binary's own configuration loads. It doesn't ask the user to confirm.
- [ ] **Step 4: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 5: Commit** `adapter:`, `intake:` and `cli:`, one each.

### Task 13: The round trip, written

**Files:**
- Create: `test/suite/remote.go`, `test/system/adapter/intake_test.go`
- Modify: `AGENTS.md`

**Interfaces:**
- Produces: `suite.RemoteOf(t *testing.T, e *env.Env) (incusConf, remote string)`. It writes an Incus client configuration into `t.TempDir()`, whose only remote is the environment at its members' addresses, with the environment's client certificate and the cluster's certificate.

- [ ] **Step 1: Add the sentence to `AGENTS.md`,** beside the rule on `--cluster`: `A system test may use --cluster when it sets INCUS_CONF to a directory that it made, whose only remote is its own environment. --yes and model record stay forbidden with it.` Commit `docs: Let a system test name its own environment by a remote`.
- [ ] **Step 2: Write `TestInitFromACluster`.** Its topology has a pool on drives with `in_local` for two nodes and a `local_quota`, as 12a's test in `test/system/cluster/storage` has it. It runs the built `virga` with `INCUS_CONF` set, and never with `--yes`. It asserts, in this order:
  1. Before the import it sets one secret field on `node-1` through the IncusOS API. Start with the provider's `config` key `token`, and Task 15 changes the field if it disturbs the node.
  2. `virga init --cluster` in an empty directory exits 0, names the field's path and never its value, and names nothing outside `hardware`.
  3. The written topology equals the one that built the cluster in the nodes, the pools, `in_local` and `local_quota`, and in the drives but for their names.
  4. Each node's `hardware` equals the seeds that `internal/seed` wrote for it, but for the listed differences: the secret field, which has the mark. Any other difference fails the test and is printed as a diff of the two YAML documents.
  5. `virga incusos media node-1` in that directory exits 2 and names the path.
  6. `virga status --cluster --format json` in that directory has no `lines`, `incusos.trusted` fails with no reason but `using swtpm` and `incus-agent is/was fully enabled`, and every other check holds.
- [ ] **Step 3: Run** `just check && just test`, which builds the system tests and doesn't run them. Expected: PASS.
- [ ] **Step 4: Commit** `tests: Import a virtual cluster and compare it with what built it`.

### Task 14: The documents

**Files:**
- Modify: `docs/superpowers/specs/2026-12-29-cli-design.md`, `2026-12-29-topology-design.md`, `2026-12-29-module-interface-design.md`, `2026-12-29-module-cluster-design.md`, `2026-12-29-module-linstor-design.md`, `2026-12-29-module-incusos-design.md`, `2026-12-29-harness-design.md`, `2026-12-29-real-clusters-design.md`, `README.md`, `docs/TESTING.md`

Write each with the `/simple-english` skill. The list of the spec's section "What this stage changes elsewhere" is the list of what each gets.

- [ ] **Step 1:** The designs, each with what that list names for it. linstor's design gets the gate of Task 8 and the exception to its sentence on a join without the section.
- [ ] **Step 2:** `README.md` gets the way in from a running cluster in "Getting Started", after the one for a new virtual cluster. It has the sentence that the import names IncusOS configuration outside the topology only where it differs from a plain install, and the sentence that a second import into an empty directory and a diff of the two files shows what changed on the cluster since, `hardware` included.
- [ ] **Step 3:** `docs/TESTING.md` names the round trip in the row of the area `adapter`, without commits, phases or proof details.
- [ ] **Step 4: Run** `just check`. Expected: clean.
- [ ] **Step 5: Commit** `docs: Describe the start from a running cluster`.

### Task 15: The proof, and the stage is built

This task is the controller's, and no implementer runs it. Before a heavy run, make sure that the host has the free memory that the run needs, and name the remote `virga:` in every incus command.

- [ ] **Step 1: Run** `just check && just test`. Expected: PASS.
- [ ] **Step 2: Confirm in the code the two rows of the spec's table in "LINSTOR without a section"** on the checks and on an update. If one of them is otherwise, stop and tell the user.
- [ ] **Step 3: Run** `just test system adapter`. On the first run, read what the import names outside `hardware` and correct the plain values of Task 3's table from it, each with a look at IncusOS's source for why it has that value. Expected at the end: PASS.
- [ ] **Step 4: If the secret field disturbs the node,** pick another one, and put what the node did into `docs/UPSTREAM.md`.
- [ ] **Step 5: If a check other than `incusos.trusted` fails through the remote,** add it to the spec's table with its reason, or correct what makes it fail, and tell the user which.
- [ ] **Step 6: Run the areas that the branch touches,** `cluster` and `install` for the modules and the engine packages, as `docs/TESTING.md` says. Expected: PASS.
- [ ] **Step 7: Run the scenarios of `examples/cluster-linstor`,** for the join gate and the new check. Expected: PASS.
- [ ] **Step 8: Try the import by hand** on the environment that Step 3 left, in an empty directory and in a copy of `examples/cluster-basic` for the report on the root. Put what it prints in the pull request, with no address of a real cluster in it.
- [ ] **Step 9: Change the documents.** In the phase 12 design, the section of 12d starts with the sentence that the stage is built, as 12c's does. `docs/ROADMAP.md` says that phase 12 is built, and its Further work gets the live proof of the import of the linstor section. `docs/UPSTREAM.md` gets a row for each fact about IncusOS that the work found.
- [ ] **Step 10: Commit** `docs: Phase 12d is built`.
