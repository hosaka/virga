# Phase 1: One Machine Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go library that creates a virtual environment on the `virga` Incus remote, installs IncusOS on one node from a pinned release, proves it ready, snapshots and restores it, and deletes it without a trace.

**Architecture:** Six engine packages, each with one job: `topology` describes the cluster, `release` keeps and serves IncusOS releases, `seed` writes a node's seed image, `substrate` is the only code that talks to the host's Incus, `env` holds an environment's state on its project, and `install` runs the eight install steps. There is no CLI and no module in this phase. A system test drives the library.

**Tech Stack:** Go 1.26.10, `github.com/lxc/incus/v7` (client, `shared/api`, `shared/cliconfig`, `shared/tls`, `shared/units`), `github.com/lxc/incus-os/incus-osd/api` with `seed` and `images`, `go.yaml.in/yaml/v4`, `golang.org/x/sync/errgroup`, `github.com/klauspost/pgzip`, `github.com/kdomanski/iso9660`.

**Spec:** `docs/SPEC.md` section 14 "Phase 1: one machine", which draws on sections 3.1, 4.1, 5.2, 5.3, 5.4, 5.8, 8.1, 8.2 and 15.1. Read those before a task. Where this plan and the spec differ, the spec is right, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`, Go 1.26.10. Package names are the ones in SPEC 5.1.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. `just check` runs the license check.
- `github.com/lxc/incus-os/incus-osd` is pinned at the pseudo-version the chosen Incus release's own `go.mod` pins.
- **Never run a bare `incus` command.** This workstation's default remote is a production cluster. Every manual command names the `virga:` remote. Code reaches the host only through the remote named `virga` and never falls back to `local` or the default.
- Virga changes or deletes only what carries `user.virga.owned`, or sits inside a project that does. The existing pool `selfhosted-test` belongs to another harness. Use it only if the user sets `VIRGA_POOL` to it.
- The substrate reaches the host only through the Incus API, never through a host path.
- Seed files are `<name>.yaml`. IncusOS silently ignores `.yml` on a seed device.
- Exact values from the spec: root disk `50GiB`, memory `4GiB`, cpu `2`, data drive `4GiB`, bridge MTU `9000`, bridge `.1`, nodes from `.11`, DHCP `.129` to `.254`, update channel `virga-pinned`, `check_frequency: never`, `auto_reboot: false`, fallback listener `:8445`, every disk `io.bus: virtio-scsi`, loop pool `virga` at `200GiB`.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `go.mod: Add X` for `go.mod` and `go.sum` alone, `tests:` for `test/system/`, `tools:` for the justfile and linter config, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit the package before the system test that uses it.
- Unit tests only where logic is pure. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`.
- A new dependency: `go get` it, write the code that uses it, run `go mod tidy`, then commit `go.mod` and `go.sum` alone first and the code after.

## Before the first system test

The user does these once. An executor asks, it doesn't do them.

1. `incus remote add virga unix://`
2. Choose the pool. Either let Virga create the loop-backed pool `virga` (200GiB sparse, under the Incus daemon's disks directory), or export `VIRGA_POOL=<existing btrfs pool>`.
3. `export VIRGA_SECUREBOOT=true` on this workstation, whose generic firmware has no Secure Boot.

A release costs about 850 MB of downloads into `~/.cache/virga/releases/`, and the system tests use two.

## Review Focus

1. **A request to the mirror for a path the index doesn't list,** `/os/<version>/../../etc/passwd` or an unknown file, gets 404 and reads nothing outside the store. Test in Task 3.
2. **A download that is cut short or fails its `sha256`** leaves no file at the final path, and the next call downloads again. Test in Task 2.
3. **The `virga` remote is missing** from the Incus client's configuration. `substrate.Connect` refuses with the exact line to run and doesn't try another remote. Test in Task 5.
4. **A project named `virga-<x>` without Virga's mark** is neither opened nor deleted. Test in Task 5.
5. **`env.Create` fails halfway,** on a refused pool driver for one. Nothing of the environment is left, and `env.Delete` on a half-made environment succeeds. Test in Task 7.

---

## File structure

| File | Responsibility |
|---|---|
| `topology/topology.go` | the `Topology` struct, YAML, defaults, validation |
| `topology/reference.yaml`, `topology/reference.go` | the embedded reference topology |
| `release/index.go` | parse `index.sjson`, pick releases and files |
| `release/store.go` | the release store: fetch, verify, decompress |
| `release/mirror.go` | the HTTP mirror |
| `seed/seed.go` | a node's seed files from IncusOS's types |
| `seed/image.go` | the `SEED_DATA` image |
| `substrate/host.go` | connect to `virga`, the pool, a free subnet |
| `substrate/project.go` | marked projects, the bridge, ISO volumes, deletion |
| `substrate/machine.go` | a machine: create, devices, power, snapshots, console, exec |
| `env/env.go` | create, open, delete, the project keys |
| `env/plan.go` | pure helpers: addresses, MACs, bridge name, settings |
| `install/api.go` | a small client for a node's IncusOS API |
| `install/install.go` | the eight steps, in parallel over nodes |
| `test/system/*_test.go` | system tests, tag `system` |

---

### Task 1: topology

**Files:**
- Create: `topology/topology.go`, `topology/reference.go`, `topology/reference.yaml`
- Test: `topology/topology_test.go`
- Modify: `go.mod`, `go.sum`

**Interfaces:**
- Produces:

```go
type Topology struct {
	Name     string         `yaml:"name"`
	Release  string         `yaml:"release"`
	Domain   string         `yaml:"domain"`
	Timezone string         `yaml:"timezone"`
	Nodes    []Node         `yaml:"nodes"`
	Virtual  Virtual        `yaml:"virtual"`
	Modules  map[string]any `yaml:"modules,omitempty"`
}
type Node struct {
	Name     string   `yaml:"name"`
	Drives   []Drive  `yaml:"drives,omitempty"`
	Hardware Hardware `yaml:"hardware,omitempty"`
}
type Drive struct {
	Name string `yaml:"name"`
	ID   string `yaml:"id,omitempty"`
}
type Hardware struct {
	Install *seed.Install `yaml:"install,omitempty"` // incus-osd/api/seed
	Network *seed.Network `yaml:"network,omitempty"`
}
type Virtual struct {
	CPU    int               `yaml:"cpu"`
	Memory string            `yaml:"memory"`
	Root   string            `yaml:"root"`
	Drives map[string]string `yaml:"drives,omitempty"` // drive name to size
}

func Parse(data []byte) (*Topology, error) // unknown fields are errors, defaults applied, validated
func Load(path string) (*Topology, error)
func Reference() *Topology                 // a fresh copy each call
func (t *Topology) YAML() ([]byte, error)
func (t *Topology) Validate() error
func (t *Topology) DriveSize(drive string) string
```

- [ ] **Step 1: Add the dependencies.** `go get github.com/lxc/incus/v7@latest go.yaml.in/yaml/v4`, then `go get github.com/lxc/incus-os/incus-osd@<the pseudo-version in that Incus release's go.mod>`.

- [ ] **Step 2: Write the failing tests** in `topology/topology_test.go`:

```go
func TestReferenceTopology(t *testing.T) {
	r := topology.Reference()
	require(t, r.Name == "reference" && r.Domain == "virga.test" && r.Timezone == "UTC")
	require(t, len(r.Nodes) == 3 && r.Nodes[0].Name == "node-1")
	require(t, r.Nodes[2].Drives[0].Name == "data")
	require(t, r.Virtual.CPU == 2 && r.Virtual.Memory == "4GiB" && r.Virtual.Root == "50GiB")
	require(t, r.DriveSize("data") == "4GiB")
}

func TestParseAppliesDefaults(t *testing.T) {
	got, err := topology.Parse([]byte("name: one\nnodes: [{name: a, drives: [{name: d1}]}]\n"))
	// err == nil, CPU 2, Memory "4GiB", Root "50GiB", DriveSize("d1") "4GiB", Timezone "UTC"
}

func TestRoundTrip(t *testing.T) // Parse(Reference().YAML()) deep-equals Reference()

func TestValidateRefuses(t *testing.T) {
	// table, each case one mutation of Reference() and a substring of the error:
	// empty name                         "name"
	// two nodes named node-1             "node-1"
	// drive name "my-data"               "letters and digits"
	// drive name of 31 characters        "30"
	// drive named "root"                 "reserved"   (also vtpm, eth0, install, seed)
	// Virtual.Root "20GiB"               "50GiB"
	// Virtual.Memory "lots"              "memory"
	// unknown top-level key "nodez"      via Parse, any error
}
```

`require` is a three-line local helper that calls `t.Fatalf`. No assertion library.

- [ ] **Step 3: Run `go test ./topology/`.** Expected: FAIL, package doesn't compile.

- [ ] **Step 4: Write `topology/reference.yaml`** as SPEC 8.1 gives it (three nodes, `virtual.drives: {data: 4GiB}`, `modules.cluster.pools`), with `cpu: 2`, `memory: 4GiB`, `root: 50GiB` spelled out. Embed it with `//go:embed`.

- [ ] **Step 5: Implement the package.** Sizes parse with `units.ParseByteSizeString` from `incus/v7/shared/units`. The drive name rule is `^[A-Za-z0-9]{1,30}$`. Defaults: cpu 2, memory `4GiB`, root `50GiB`, a drive without a size `4GiB`, timezone `UTC`.

- [ ] **Step 6: Run `go test ./topology/`, then `just fmt && just check`.** Expected: PASS, exit 0.

- [ ] **Step 7: Commit** twice: `go.mod: Add the Incus and IncusOS packages and yaml`, then `topology: Add the topology struct and the reference topology`.

---

### Task 2: release index and store

**Files:**
- Create: `release/index.go`, `release/store.go`
- Test: `release/index_test.go`, `release/store_test.go`
- Modify: `go.mod`, `go.sum` (`github.com/klauspost/pgzip`)

**Interfaces:**
- Produces:

```go
const Upstream = "https://images.linuxcontainers.org/os"

type Index struct {
	images.Index        // incus-osd/api/images
	Signed       []byte // index.sjson exactly as fetched
}

func ParseIndex(sjson []byte) (*Index, error)
func (i *Index) Stable() []string                                // versions on "stable", in index order, newest first
func (i *Index) Update(version string) (images.UpdateFull, bool)
func (i *Index) File(version, filename string) (images.UpdateFile, bool)

type Store struct {
	Dir      string       // <cache>/virga/releases
	Upstream string
	Client   *http.Client // nil means http.DefaultClient
}

func DefaultDir() string // $XDG_CACHE_HOME or ~/.cache, then /virga/releases
func (s *Store) Fetch(ctx context.Context) (*Index, error)                // upstream's index, nothing stored
func (s *Store) Resolve(ctx context.Context, want string) (string, error) // "" is the newest stable
func (s *Store) Ensure(ctx context.Context, version string) (*Index, error)
func (s *Store) Index(version string) (*Index, error)                     // the stored copy
func (s *Store) File(ctx context.Context, version, filename string) (path string, err error)
func (s *Store) ISO(ctx context.Context, version string) (path string, err error)
```

Decisions:
- `index.sjson` is a clear-signed S/MIME message: MIME headers, a `multipart/signed` body whose first part is `text/plain` holding the JSON. Read it with `net/mail`, `mime` and `mime/multipart`. The engine doesn't verify the signature, nodes do.
- Layout: `<Dir>/<version>/index.sjson` and `<Dir>/<version>/<filename>`, where a filename such as `x86_64/incus.raw.gz` keeps its directory.
- `Ensure` fetches upstream's index. When it lists the version it replaces the stored copy. When it doesn't, the stored copy stands, and with no stored copy it is an error that says the release is neither upstream nor in the store.
- `File` downloads `<Upstream>/<version>/<filename>` to a temporary file in the same directory, hashes while it writes, and renames into place only when the `sha256` matches the index. A file already in place is returned without a request.
- `ISO` picks the file of type `image-iso` for the host architecture (`amd64` is `x86_64`, `arm64` is `aarch64`), fetches it with `File`, and decompresses it with pgzip to the same name without `.gz`, again through a temporary file. A decompressed ISO already in place is returned.

- [ ] **Step 1: Write the failing tests.** A test helper `signedIndex(t, images.Index) []byte` wraps the JSON in the framing below, and `upstream(t, idx, files map[string][]byte) *httptest.Server` serves `/index.sjson` and `/<version>/<filename>`, computing each file's `sha256` and size into the index.

```
MIME-Version: 1.0
Content-Type: multipart/signed; protocol="application/x-pkcs7-signature"; micalg="sha-256"; boundary="----B"

This is an S/MIME signed message

------B
Content-Type: text/plain\r\n
\r\n
<json>
------B
Content-Type: application/x-pkcs7-signature; name="smime.p7s"
Content-Transfer-Encoding: base64

AAAA
------B--
```

```go
func TestParseIndex(t *testing.T) {
	// updates in order: 300 [daily], 200 [testing stable], 100 [testing stable]
	// Stable() == ["200", "100"]. Update("300") found. Update("999") not found.
	// Signed equals the input bytes.
}
func TestParseIndexRejectsPlainJSON(t *testing.T) // error, not a panic
func TestResolve(t *testing.T) {
	// "" -> "200". "100" -> "100". "999" -> error naming 999.
}
func TestEnsureKeepsAPrunedRelease(t *testing.T) {
	// Ensure("100") against an upstream listing 100. Then upstream drops 100.
	// Ensure("100") still succeeds and Index("100") lists 100.
	// Ensure("050"), never stored, fails.
}
func TestFileDownloadsOnce(t *testing.T) // second call makes no request, same path, content equal
func TestFileRejectsBadHash(t *testing.T) {
	// upstream serves other bytes than the index hashed.
	// File returns an error naming the file, and the final path doesn't exist.
	// After upstream is fixed, File succeeds.
}
func TestFileCutShort(t *testing.T) // server closes mid-body: error, no file at the final path
func TestISO(t *testing.T) {
	// index lists x86_64/IncusOS_200.iso.gz of type image-iso, gzip of "isobytes".
	// ISO("200") returns a path ending IncusOS_200.iso whose content is "isobytes".
}
```

- [ ] **Step 2: Run `go test ./release/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `release/index.go` and `release/store.go`.**
- [ ] **Step 4: Run `go test ./release/` and `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `go.mod: Add pgzip`, then `release: Add the index reader and the release store`.

---

### Task 3: the mirror

**Files:**
- Create: `release/mirror.go`
- Test: `release/mirror_test.go`

**Interfaces:**
- Consumes: `Store.Index`, `Store.File`, `Index.File` from Task 2.
- Produces:

```go
type Mirror struct{ /* unexported */ }

func (s *Store) Handler(version string) http.Handler // serves /os/index.sjson and /os/<version>/<filename>
func StartMirror(ctx context.Context, s *Store, version, host string) (*Mirror, error) // listens on host:0
func (m *Mirror) URL() string  // "http://<host>:<port>/os"
func (m *Mirror) Close() error
```

Decisions:
- `/os/index.sjson` is the stored index of `version`, byte for byte.
- `/os/<v>/<filename>` is served only when that stored index lists `<filename>` under `<v>`. The handler looks the pair up in the index and never joins request text into a path. Anything else is 404.
- A listed file not yet in the store is fetched through `Store.File` and then served, so a node asks only the mirror and a file is downloaded when first needed.
- Only `GET` and `HEAD`.

- [ ] **Step 1: Write the failing tests** with `httptest.NewServer(store.Handler("200"))` over the Task 2 helpers:

```go
func TestMirrorServesTheSignedIndexUnchanged(t *testing.T) // body == stored Signed
func TestMirrorFetchesThrough(t *testing.T)                // GET /os/200/x86_64/incus.raw.gz: 200, bytes equal, upstream hit once over two GETs
func TestMirrorRefusesUnlistedPaths(t *testing.T) {
	// each is 404 and upstream sees no request:
	// /os/200/x86_64/nope.gz
	// /os/999/x86_64/incus.raw.gz
	// /os/200/../../etc/passwd   (sent raw, with a request whose URL.Path is set by hand)
	// /index.sjson
}
func TestMirrorRefusesPost(t *testing.T) // 405
func TestStartMirror(t *testing.T)       // on 127.0.0.1, URL() answers /index.sjson, Close stops it
```

- [ ] **Step 2: Run `go test ./release/ -run Mirror`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `release/mirror.go`.**
- [ ] **Step 4: Run `go test ./release/` and `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `release: Add the mirror`.

---

### Task 4: seeds and the seed image

**Files:**
- Create: `seed/seed.go`, `seed/image.go`
- Test: `seed/seed_test.go`, `seed/image_test.go`
- Modify: `go.mod`, `go.sum` (`github.com/kdomanski/iso9660`)

**Interfaces:**
- Produces:

```go
const Label = "SEED_DATA"

type Node struct {
	Name, Domain, Timezone string
	MAC                    string
	Address                netip.Prefix // the node's address with its /24
	Gateway                netip.Addr   // also the nameserver
	ClientCertificate      string       // PEM
	MirrorURL              string       // http://<gateway>:<port>/os
	Applications           []string     // "incus" in this phase
}

func Files(n Node) (map[string][]byte, error) // file name to YAML
func Image(w io.Writer, files map[string][]byte) error
```

Decisions:
- Every seed is marshalled from IncusOS's own types in `incus-osd/api/seed` (`Install`, `Network`, `Incus`, `Update`, `Provider`, `Applications`) with `Version: "1"`, and `Update.Validate()` is called where the type has it.
- File names: `install.yaml`, `network.yaml`, `incus.yaml`, `update.yaml`, `provider.yaml`, `applications.yaml`.
- `Image` writes an ISO 9660 image with volume identifier `SEED_DATA` and the files at its root. The function is named for what it makes, not its format, because SPEC 4.1 keeps a FAT image as the fallback.

- [ ] **Step 1: Write the failing tests.** `Files` is checked by unmarshalling each file into a `map[string]any` and comparing the values SPEC 5.3 and 5.4 fix:

```go
func TestFiles(t *testing.T) {
	n := seed.Node{Name: "node-1", Domain: "virga.test", Timezone: "UTC", MAC: "02:76:67:00:00:01",
		Address: netip.MustParsePrefix("10.171.0.11/24"), Gateway: netip.MustParseAddr("10.171.0.1"),
		ClientCertificate: "PEM", MirrorURL: "http://10.171.0.1:4000/os", Applications: []string{"incus"}}
	// exactly six files, each named <x>.yaml, none .yml
	// install.yaml:      target.id == "scsi-0QEMU_QEMU_HARDDISK_incus_root"
	// network.yaml:      dns.hostname "node-1", dns.domain "virga.test", dns.nameservers ["10.171.0.1"],
	//                    time.timezone "UTC", one interface: name "uplink", hwaddr the MAC,
	//                    addresses ["10.171.0.11/24"], routes [{to "0.0.0.0/0", via "10.171.0.1"}],
	//                    roles [management cluster instances]
	// incus.yaml:        apply_defaults false, preseed.certificates [{name "virga", type "client", certificate "PEM"}]
	// update.yaml:       auto_reboot false, channel "virga-pinned", check_frequency "never"
	// provider.yaml:     name "images", config.server_url "http://10.171.0.1:4000/os"
	// applications.yaml: applications [{name "incus"}]
}
func TestImage(t *testing.T) {
	// Image into a buffer, open it with iso9660.OpenImage.
	// The volume identifier is "SEED_DATA".
	// The root holds six entries whose names, lowercased with any ";1" dropped, are the six file names,
	// and install.yaml's content reads back equal.
}
```

- [ ] **Step 2: Run `go test ./seed/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `seed/seed.go` and `seed/image.go`.** The writer is `iso9660.NewWriter`, `AddFile`, `WriteTo(w, seed.Label)`, with `Cleanup` deferred.
- [ ] **Step 4: Run `go test ./seed/` and `just fmt && just check`.** Expected: PASS, exit 0. The license check must accept `kdomanski/iso9660` (BSD-2-Clause).
- [ ] **Step 5: Commit** `go.mod: Add iso9660`, then `seed: Add the seed files and the seed image`.

---

### Task 5: substrate, the host and its projects

**Files:**
- Create: `substrate/host.go`, `substrate/project.go`
- Test: `substrate/host_test.go` (unit), `test/system/main_test.go`, `test/system/host_test.go`
- Modify: `justfile`, `.golangci.yml`

**Interfaces:**
- Produces:

```go
const (
	Remote      = "virga"
	OwnedKey    = "user.virga.owned"
	DefaultPool = "virga"
)

var ErrNoRemote = errors.New(...) // message ends with the line: incus remote add virga unix://

type Host struct{ /* an incus.InstanceServer */ }

func Connect() (*Host, error)                 // INCUS_CONF or the Incus client's default config path
func connect(configPath string) (*Host, error) // what Connect calls, and what the unit test calls

func (h *Host) EnsurePool(given string) (name string, created bool, err error)
func (h *Host) FreeSubnet() (netip.Prefix, error)

type Project struct{ /* host, name, project-scoped server */ }

func (h *Host) CreateProject(name string, keys map[string]string) (*Project, error)
func (h *Host) OpenProject(name string) (*Project, error)
func (h *Host) DeleteProject(name string) error
func (p *Project) Name() string
func (p *Project) Keys() (map[string]string, error)       // the user.virga.* keys
func (p *Project) SetKeys(keys map[string]string) error

type Bridge struct {
	Name     string
	Gateway  netip.Prefix // 10.171.0.1/24
	DHCPFrom netip.Addr
	DHCPTo   netip.Addr
}

func (p *Project) CreateBridge(b Bridge) error
func (p *Project) ImportISO(pool, volume string, r io.Reader) error
func (p *Project) HasVolume(pool, volume string) (bool, error)
func (p *Project) DeleteVolume(pool, volume string) error // missing is fine
```

Decisions:
- `connect` loads the config with `cliconfig.LoadConfig`, looks up the remote named `virga` and nothing else, and returns `ErrNoRemote` when it's absent.
- `EnsurePool("")` uses the pool `virga` and creates it when missing: driver `btrfs`, `size: 200GiB`, marked with `OwnedKey`. A given pool must exist and is never changed. Either way the driver is checked: `btrfs` passes, `dir` is refused because it copies every disk at each snapshot, any other driver is refused as not yet proven.
- `FreeSubnet` returns the first `10.171.N.0/24`, N from 0, that overlaps no address on any network the host reports (`GetNetworkNames`, `GetNetworkState`).
- A project is created with `features.profiles` and `features.storage.volumes` `true`, `features.networks` `false`, the given keys and `OwnedKey: "true"`.
- `OpenProject` and `DeleteProject` return an error naming the project when it lacks `OwnedKey`. `DeleteProject` on a missing project succeeds.
- `DeleteProject` works on a half-made project and removes, in order: its instances (stopped by force first), its custom volumes on every pool, every bridge whose config carries `OwnedKey` and the key `user.virga.project` equal to this project, then the project.
- `CreateBridge` makes a managed bridge in the default project with `ipv4.address`, `ipv4.nat: "true"`, `ipv4.dhcp.ranges: "<from>-<to>"`, `ipv6.address: "none"`, `bridge.mtu: "9000"`, `OwnedKey: "true"` and `user.virga.project: <project>`.
- `ImportISO` is `CreateStoragePoolVolumeFromISO` on the project's server, waited to its end.
- No `raw.dnsmasq` leases yet. Nodes have static addresses, and nothing in this phase takes one by DHCP.

- [ ] **Step 1: Add `just system` and lint the tagged tests.** In `justfile`:

```just
[arg('args', help='Passed to go test, e.g. -run TestName')]
[doc('run the system tests (needs KVM, swtpm and the `virga` Incus remote)')]
system *args: (onpath 'go')
    go test -tags system -count=1 -p 1 -timeout 120m -v {{ args }} ./test/system/...
```

In `.golangci.yml` add `run: {build-tags: [system]}`. Commit `tools: Add the system test recipe`.

- [ ] **Step 2: Write the failing unit test** in `substrate/host_test.go`:

```go
func TestConnectRefusesWithoutTheVirgaRemote(t *testing.T) {
	// a temp config.yml with default-remote "prod" and remotes {prod: {addr: "https://192.0.2.1:8443"}}
	// connect(path) returns an error that errors.Is ErrNoRemote
	// and whose text contains "incus remote add virga unix://".
	// It returns in under a second, so nothing was dialled.
}
```

- [ ] **Step 3: Write the failing system tests.** `test/system/main_test.go` (tag `system`) has `host(t) *substrate.Host`, which calls `substrate.Connect` and `t.Fatal`s with the error, and `name(t) string`, which returns `sys-` plus eight random hex characters and registers a cleanup that calls `DeleteProject("virga-" + name)`.

```go
func TestPoolIsBtrfs(t *testing.T) {
	// EnsurePool(os.Getenv("VIRGA_POOL")) succeeds. A second call returns created == false.
}
func TestProjectAndBridge(t *testing.T) {
	// subnet := FreeSubnet(). CreateProject("virga-"+n, {"user.virga.id": "abc"}).
	// Keys() holds user.virga.id "abc" and user.virga.owned "true".
	// CreateBridge with the subnet's .1, .129, .254. FreeSubnet() now returns another subnet.
	// DeleteProject. OpenProject fails. The bridge is gone. DeleteProject again succeeds.
}
func TestUnmarkedProjectIsNotTouched(t *testing.T) {
	// create a project "virga-"+n through the raw client, with no user.virga.owned.
	// OpenProject and DeleteProject both fail naming it. The project still exists. Clean up through the raw client.
}
```

- [ ] **Step 4: Run `go test ./substrate/` and `just system -run 'Pool|Project'`.** Expected: FAIL, doesn't compile.
- [ ] **Step 5: Implement `substrate/host.go` and `substrate/project.go`.**
- [ ] **Step 6: Run `go test ./substrate/`, `just system -run 'Pool|Project'`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 7: Commit** `substrate: Add the host, the pool and marked projects`, then `tests: Add system tests for the host and its projects`.

---

### Task 6: substrate, a machine

**Files:**
- Create: `substrate/machine.go`
- Test: `test/system/machine_test.go`

**Interfaces:**
- Consumes: `Project`, `Bridge`, `ImportISO` from Task 5.
- Produces:

```go
type MachineSpec struct {
	Name       string
	CPU        int
	Memory     string
	SecureBoot bool
	Pool       string
	RootSize   string
	Bridge     string
	MAC        string
	Drives     []DriveSpec
}
type DriveSpec struct{ Name, Size string }

type Machine struct{ /* project, name */ }

func (p *Project) CreateMachine(s MachineSpec) (*Machine, error)
func (p *Project) Machine(name string) *Machine
func (m *Machine) Name() string
func (m *Machine) AttachISO(device, pool, volume string, bootPriority int) error // 0 leaves boot.priority unset
func (m *Machine) Detach(device string) error
func (m *Machine) Start() error
func (m *Machine) Stop(grace time.Duration) error // clean within grace, then by force. Stopped already is fine.
func (m *Machine) Running() (bool, error)
func (m *Machine) Snapshot(name string) error     // the machine and each of its drive volumes, under one name
func (m *Machine) Restore(name string) error
func (m *Machine) ConsoleLog() (string, error)
func (m *Machine) AgentReady() (bool, error)
func (m *Machine) Exec(ctx context.Context, argv ...string) (stdout string, err error)
```

Decisions:
- The instance is `virtual-machine`, created from source type `none`, stopped. Config: `limits.cpu`, `limits.memory`, `security.secureboot` as `"true"` or `"false"`, `systemd.credential.fully-enable-incus-agent: "true"`.
- Devices: `root` (disk, `path: /`, pool, size, `io.bus: virtio-scsi`), `vtpm` (tpm), `eth0` (nic, `network`, `hwaddr`), and one disk per drive named after it, `io.bus: virtio-scsi`, whose source is a custom block volume named `<machine>-<drive>` created on the pool at the drive's size.
- `Snapshot` and `Restore` fail when the machine runs. `Restore` sets `Restore` on the instance and on each drive volume, and never recreates the machine.
- `Exec` fails on a non-zero exit with stderr in the error. `AgentReady` is true when the instance state reports a process count of zero or more.

- [ ] **Step 1: Write the failing system test:**

```go
func TestMachineLifecycle(t *testing.T) {
	// project and bridge as in Task 5. CreateMachine{Name "node-1", CPU 2, Memory "4GiB",
	//   SecureBoot from VIRGA_SECUREBOOT, RootSize "50GiB", MAC "02:76:67:00:00:01",
	//   Drives [{"data", "4GiB"}]}.
	// Through the raw client: type virtual-machine, status Stopped, the devices root, vtpm, eth0, data,
	//   root and data carry io.bus virtio-scsi, the volume node-1-data exists as a block volume.
	// Snapshot("empty"). ImportISO of a 1 MiB buffer as "seedtest", AttachISO("seed", pool, "seedtest", 0).
	// Restore("empty"): the device "seed" is gone again, which shows the restore brought the config back.
	// Snapshot("empty") a second time fails, the name is taken. Running() is false.
	// DeleteProject removes the machine, both volumes and the bridge.
}
```

- [ ] **Step 2: Run `just system -run Machine`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `substrate/machine.go`.**
- [ ] **Step 4: Run `just system -run Machine`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `substrate: Add machines and their snapshots`, then `tests: Add a system test for a machine's lifecycle`.

---

### Task 7: env

**Files:**
- Create: `env/env.go`, `env/plan.go`
- Test: `env/plan_test.go` (unit), `test/system/env_test.go`

**Interfaces:**
- Consumes: Tasks 1, 5 and 6.
- Produces:

```go
const EmptySnapshot = "empty" // layer keys rename it in phase 4

type Settings struct {
	Pool       string `json:"pool"`       // "" until Create resolves it
	SecureBoot bool   `json:"secureboot"`
}

func SettingsFromEnv() (Settings, error) // VIRGA_POOL, VIRGA_SECUREBOOT (strconv.ParseBool, unset is false)

type Spec struct {
	Name     string             // "" is the topology's name
	Topology *topology.Topology
	Release  string             // resolved by the caller, required
	Settings Settings
}

type Env struct {
	Name, ID, Release string
	Topology          *topology.Topology
	Subnet            netip.Prefix
	Settings          Settings
	ClientCertificate []byte // PEM
	ClientKey         []byte // PEM
	Project           *substrate.Project
}

func Create(h *substrate.Host, s Spec) (*Env, error)
func Open(h *substrate.Host, name string) (*Env, error)
func Delete(h *substrate.Host, name string) error
func ProjectName(env string) string                 // "virga-" + env
func BridgeName(env string) string                  // "vg-" + first 8 hex of sha256(env)
func (e *Env) Gateway() netip.Addr                  // .1
func (e *Env) NodeAddress(node string) netip.Prefix // .11 for the first node, in topology order, with /24
func (e *Env) MAC(node string) string               // "02:76:67:" + first 3 bytes of sha256(ID + "/" + node)
func (e *Env) Machine(node string) *substrate.Machine
```

Decisions:
- `Create` in order: validate the topology, `EnsurePool`, `FreeSubnet`, generate the client certificate with `tls.GenerateMemCert(true, false)` from `incus/v7/shared/tls`, create the project with its keys, the bridge, one machine per node, and the `empty` snapshot of each. When any step fails it calls `Delete` and returns the first error.
- Project keys written, with the names of SPEC 5.8: `user.virga.schema` `"1"`, `user.virga.id` (16 random hex), `user.virga.topology` (YAML), `user.virga.release`, `user.virga.subnet`, `user.virga.host` (the settings as JSON, pool resolved), `user.virga.client.certificate`, `user.virga.client.key`. The schema check and the lock are phase 2.
- `Open` rebuilds an `Env` from those keys alone.
- `Delete` is `DeleteProject(ProjectName(name))`. It never deletes the pool.
- An environment with more than 118 nodes is refused, since node addresses stop below the DHCP range.

- [ ] **Step 1: Write the failing unit tests** in `env/plan_test.go`:

```go
func TestBridgeName(t *testing.T)  // len == 11, prefix "vg-", stable, differs for "a" and "b"
func TestAddresses(t *testing.T) {
	// subnet 10.171.4.0/24, reference topology:
	// Gateway 10.171.4.1, NodeAddress("node-1") 10.171.4.11/24, node-3 10.171.4.13/24
}
func TestMAC(t *testing.T)         // matches ^02:76:67(:[0-9a-f]{2}){3}$, differs per node and per ID
func TestSettingsFromEnv(t *testing.T) {
	// unset: {"" false}. VIRGA_POOL=p VIRGA_SECUREBOOT=true: {"p" true}. VIRGA_SECUREBOOT=maybe: error naming the variable.
}
```

- [ ] **Step 2: Write the failing system tests:**

```go
func TestEnvCreateOpenDelete(t *testing.T) {
	// one-node topology: Reference() with Nodes[:1] and Name set to name(t).
	// Create. The project virga-<name> has the eight keys. The machine node-1 is stopped and has the snapshot "empty".
	// Open(name) equals what Create returned, field by field, Project aside.
	// Delete. Through the raw client: no project, no bridge BridgeName(name), no volume of it on the pool.
	// The pool still exists with the config it had before Create.
}
func TestEnvCreateCleansUpAfterAFailure(t *testing.T) {
	// through the raw client, create an unmarked bridge named BridgeName(name) first,
	// so Create fails at its bridge, after it made the project.
	// Create returns an error. The project virga-<name> doesn't exist.
	// The foreign bridge is still there, unmarked things aren't touched. Delete(name) succeeds.
	// Remove the bridge through the raw client.
}
```

- [ ] **Step 3: Run `go test ./env/` and `just system -run Env`.** Expected: FAIL, doesn't compile.
- [ ] **Step 4: Implement `env/plan.go` and `env/env.go`.**
- [ ] **Step 5: Run `go test ./env/`, `just system -run Env`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 6: Commit** `env: Add environments and their project keys`, then `tests: Add system tests for environments`.

---

### Task 8: the node API client

**Files:**
- Create: `install/api.go`
- Test: `install/api_test.go`

**Interfaces:**
- Produces, unexported, for Task 9:

```go
type nodeAPI struct{ /* base URL, *http.Client */ }

func newNodeAPI(address netip.Addr, certPEM, keyPEM []byte) (*nodeAPI, error) // https://<address>:8443
func (a *nodeAPI) system(ctx context.Context) (version string, ready bool, err error)  // GET /os/1.0
func (a *nodeAPI) applications(ctx context.Context) (map[string]string, error)          // name to state.version
func (a *nodeAPI) fallback(ctx context.Context) (api.SystemFallbackListener, error)   // incus-osd/api
func (a *nodeAPI) fixFallbackPort(ctx context.Context, listen string) error
```

Decisions:
- The client presents the environment's certificate and doesn't verify the node's, a self-signed certificate that doesn't exist before first boot. Pinning it comes with the model in phase 2.
- Responses are Incus's `api.Response` envelope. `system` reads `environment.os_version` and `environment.system_is_ready`.
- `applications` lists `GET /os/1.0/applications`, then reads each `GET /os/1.0/applications/<name>` into `api.Application` from `incus-osd/api`.
- `fixFallbackPort` reads `GET /os/1.0/system/fallback-listener`, sets `config.listen_address` and `PUT`s the whole `config` back with its trusted certificates. It makes no request when the address is already set.
- A base URL field lets the test point the client at `httptest`.

- [ ] **Step 1: Write the failing tests** against an `httptest.NewTLSServer` that requires a client certificate:

```go
func TestSystem(t *testing.T)       // {"environment": {"os_version": "200", "system_is_ready": true}} -> "200", true
func TestSystemNotReady(t *testing.T) // false, and a 503 is an error, not ready
func TestApplications(t *testing.T) // list ["/1.0/applications/incus"], incus state.version "200" -> {"incus": "200"}
func TestFixFallbackPort(t *testing.T) {
	// GET returns config {listen_address "", persistent false, trusted_client_certificates ["PEM"]}.
	// The PUT body's config is {listen_address ":8445", persistent false, trusted_client_certificates ["PEM"]}.
	// With listen_address already ":8445" no PUT is made.
}
func TestClientPresentsItsCertificate(t *testing.T) // the server saw a peer certificate equal to the one given
```

- [ ] **Step 2: Run `go test ./install/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `install/api.go`.**
- [ ] **Step 4: Run `go test ./install/` and `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `install: Add a client for a node's IncusOS API`.

---

### Task 9: installing nodes

**Files:**
- Create: `install/install.go`
- Test: `install/install_test.go` (unit), `test/system/install_test.go`
- Modify: `go.mod`, `go.sum` (`golang.org/x/sync`)

**Interfaces:**
- Consumes: `env.Env`, `substrate.Machine`, `release.Store`, `release.StartMirror`, `seed.Files`, `seed.Image`, `nodeAPI`.
- Produces:

```go
var ErrSecureBoot = errors.New(...) // wrapped with the node's name and the setting to change
var ErrPin = errors.New(...)        // wrapped with the node, the application and both versions

type Options struct {
	Store *release.Store
	Log   io.Writer // one line per node and step. nil discards.
}

type Status struct {
	Version         string            // os_version
	Ready           bool
	Applications    map[string]string // name to version
	FallbackAddress string
	FallbackActive  bool
}

func Nodes(ctx context.Context, e *env.Env, o Options) error                   // every node of the topology, in parallel
func Ready(ctx context.Context, e *env.Env, node string) error                 // step 6 alone, for a node that was started again
func NodeStatus(ctx context.Context, e *env.Env, node string) (Status, error)  // one read of the node's IncusOS API
```

Decisions, SPEC 5.4 step by step:
- Before the nodes: `Store.Ensure`, `Store.ISO`, import the ISO once as the volume `incusos-<release>` unless `HasVolume`, and `StartMirror` on the gateway address. The mirror is closed when `Nodes` returns.
- Per node, under `errgroup.WithContext` so one failure cancels the rest:
  1. `Stop`, `Restore(env.EmptySnapshot)`.
  2. Build the seed with `Applications: ["incus"]`, import it as `seed-<node>`, `AttachISO("install", pool, iso, 10)`, `AttachISO("seed", pool, seed, 0)`, `Start`.
  3. Poll `AgentReady` every 5 s. On each poll read `ConsoleLog`, and when it contains `Unable to determine SecureBoot state` fail at once with `ErrSecureBoot`. After 5 minutes fail with the console log's last 40 lines.
  4. Poll `Exec("journalctl", "-b", "-u", "incus-osd", "-o", "cat")` every 5 s for `IncusOS was successfully installed`. Fail at once when `Running` is false. After 20 minutes fail with the journal's last 20 lines.
  5. `Stop(120 * time.Second)`, `Detach("install")`, `Detach("seed")`, delete the seed volume, `Start`.
  6. Poll `nodeAPI.system` every 10 s until `ready`. After 15 minutes fail with the last error and the journal's last 20 lines, read through the agent.
  7. `nodeAPI.applications`: every version must equal the release, otherwise `ErrPin`, whose text names SPEC section 5.3.
  8. `fixFallbackPort(":8445")`.
- The four deadlines and two poll intervals are unexported package variables, so the unit tests shorten them.
- The `ErrSecureBoot` text: `<node>: the firmware reports no Secure Boot state with security.secureboot=false. Create the environment with VIRGA_SECUREBOOT=true (--secureboot), see SPEC.md 5.2`.
- `Nodes` returns promptly with `ctx.Err()` when the context is cancelled and leaves the machines as they are.

To unit-test steps 3 and 4 without Incus, the per-node code takes a small unexported interface that `*substrate.Machine` satisfies:

```go
type machine interface {
	Name() string
	AgentReady() (bool, error)
	ConsoleLog() (string, error)
	Running() (bool, error)
	Exec(ctx context.Context, argv ...string) (string, error)
}

func waitAgent(ctx context.Context, m machine) error
func waitInstalled(ctx context.Context, m machine) error
```

- [ ] **Step 1: Write the failing unit tests** in `install/install_test.go` with a fake `machine` and the deadlines set to 200 ms, the intervals to 10 ms:

```go
func TestWaitAgentDetectsSecureBoot(t *testing.T) {
	// ConsoleLog returns "...Unable to determine SecureBoot state. IncusOS will only boot on UEFI systems.", agent never ready.
	// errors.Is(err, ErrSecureBoot), the text contains the node's name and "VIRGA_SECUREBOOT=true",
	// and it returned well before the deadline.
}
func TestWaitAgentTimesOutWithTheConsole(t *testing.T) // text contains the console's last line
func TestWaitAgentReturnsWhenReady(t *testing.T)
func TestWaitInstalled(t *testing.T)                   // journal gains the line on the third poll: nil
func TestWaitInstalledFailsWhenTheMachineStops(t *testing.T) // Running false: error at once, names the node
func TestWaitInstalledHonoursCancel(t *testing.T)      // cancelled context: ctx.Err() within 100 ms
```

- [ ] **Step 2: Write the failing system tests** in `test/system/install_test.go`. A helper `oneNode(t, release string, s env.Settings) *env.Env` resolves the release through a `release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}`, creates a one-node environment and registers its deletion.

```go
func TestInstallNewestStable(t *testing.T) {
	// settings from SettingsFromEnv. release := Resolve(""). Nodes(ctx, e, opts) succeeds.
	// NodeStatus: Version == release, Ready, every application's version == release,
	// FallbackAddress ":8445", FallbackActive false.
	//
	// Stop(120s). Snapshot("installed"). Start. Ready(). Stop. Restore("installed"). Start.
	// Ready() succeeds again: without its TPM state the node could not unlock its disk and would never be ready.
	//
	// env.Delete. No project, bridge or volume of the environment is left, and the pool's config is unchanged.
}
func TestSecureBootIsDetected(t *testing.T) {
	// skipped unless VIRGA_SECUREBOOT is true: only a host that needs true can show a wrong false.
	// Create with SecureBoot false. Nodes fails with errors.Is(err, install.ErrSecureBoot),
	// and well inside the five minutes of step 3.
}
func TestPinHoldsThePreviousStable(t *testing.T) {
	// idx := store.Fetch. previous := idx.Stable()[1], newest := idx.Stable()[0], skipped with a reason when there is one stable only.
	// Install previous. NodeStatus: Version == previous and every application's version == previous, none == newest.
}
```

- [ ] **Step 3: Run `go test ./install/` and `just system -run 'Install|SecureBoot|Pin'`.** Expected: FAIL, doesn't compile.
- [ ] **Step 4: Implement `install/install.go`.**
- [ ] **Step 5: Run `go test ./install/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 6: Run `just system -run TestInstallNewestStable`.** Expected: PASS in roughly ten minutes on a first run, most of it downloads. When it fails, read the failure against the three open questions in Task 10 before changing code.
- [ ] **Step 7: Run `just system`,** every system test. Expected: PASS.
- [ ] **Step 8: Commit** `go.mod: Add x/sync`, `install: Install IncusOS on an environment's nodes`, then `tests: Add system tests for the install and the pin`.

---

### Task 10: settle the open questions and record the result

**Files:**
- Modify: `docs/SPEC.md` (sections 3.1, 4.1, 8.1, 10.2, 11, 15.1)

Phase 1 answers three questions the spec left open. Each has a way to tell and a rule for what to do.

- [ ] **Step 1: The seed image's names.** If Task 9's install passed step 4 with the target `scsi-0QEMU_QEMU_HARDDISK_incus_root`, IncusOS read `install.yaml` from the plain ISO 9660 image, and section 4.1's sentence about the fallback becomes a statement that plain names work. If instead the journal shows the installer without a seed, stop and report it with the journal. The FAT image is planned then, not improvised: a FAT file system on a CD-ROM device needs 2048-byte sectors, which nobody has checked.

- [ ] **Step 2: The firewall.** If step 7 passed, the node reached the mirror on the bridge address. Note in section 3.1 whether that needed anything. If the node's journal shows the provider failing to reach `http://<gateway>:<port>/os`, stop and report it. Don't change the host's firewall.

- [ ] **Step 3: Memory.** Run `TestInstallNewestStable` with the topology's memory at `3GiB`, then `2GiB` (a temporary edit of the helper, not committed). After `Ready`, read `free -m` through `Exec` and note total, used and available. Write the three results into section 8.1's memory row. Leave the default at `4GiB` and marked provisional. Lowering it is the user's call, with the numbers in front of them.

- [ ] **Step 4: Update the status.** In section 11's table, the `install` row gets "yes" under "Virtual cluster" with the date and the release it ran on. Decide tests and real hardware stay empty.

- [ ] **Step 5: Run `just check`.** Expected: exit 0.
- [ ] **Step 6: Commit** `docs: Record what phase 1 settled`.

---

## Proof

Phase 1 is done when `just check`, `just test` and `just system` all pass on the workstation, and section 14's five proofs map to these tests:

| Proof in SPEC 14 | Test |
|---|---|
| installs from the newest stable, ready, applications at the pinned release | `TestInstallNewestStable` |
| the default `false` fails at step 3 and names the setting | `TestSecureBootIsDetected` |
| a node from the previous stable keeps its applications there | `TestPinHoldsThePreviousStable` |
| stopped, snapshotted, restored, started, ready again | `TestInstallNewestStable`, second half |
| deleting leaves nothing, and the pool as it was | `TestInstallNewestStable` end, `TestEnvCreateOpenDelete` |
