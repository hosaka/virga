# Phase 2: The Model and Status Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `virga` binary that observes a virtual or a real cluster into a typed model, judges it with checks, prints it as `virga status` in every format, and explains a wait that timed out with what each node sees on its own.

**Architecture:** `model` holds the core types, the module parts, the JSON document and the check type, and reaches nothing. `module` holds the module interface, the order among modules, the `Target` a module reaches a cluster through, and the core observer. `incusos` and `cluster` are the first two modules, each an observer, a state type with its accessor, checks and diagnosis lines. `runtime` owns a run: its directory and log, the events it prints, waits and the diagnosis. `cli` is the cobra tree on top, the root package holds `virga.Setup` and `virga.Run`, and `cmd/virga` lists Virga's own modules. `env` gains the schema check and the lock.

**Tech Stack:** Go 1.26.10, `github.com/lxc/incus/v7` (`client`, `shared/api`, `shared/cliconfig`, `shared/cmd`, `shared/tls`), `github.com/lxc/incus-os/incus-osd/api`, `github.com/spf13/cobra` with `pflag`, `golang.org/x/sync/errgroup`.

**Spec:** `docs/SPEC.md` section 14 "Phase 2: the model and status", which draws on sections 5.1, 5.5, 5.6 "Waits", 5.8, 6.1, 6.2 "Its part of the model" and "Reaching a node's IncusOS API", 6.3 "Its part of the model", 7.2, 7.4, 8.2 and 9. Read those before a task. Where this plan and the spec differ, the spec is right, stop and say so.

## Global Constraints

- Module path `hosaka.cc/virga`, Go 1.26.10. Package names are the ones in SPEC 5.1.
- Every dependency must be compatible with Apache 2.0. No GPL, AGPL or LGPL code. `just check` runs the license check.
- **Never run a bare `incus` command.** This workstation's default remote is a production cluster. Every manual command names the `virga:` remote.
- **An executor never reads a real cluster.** No command with `--cluster`, no connection to any remote but `virga`. Task 11's real read is the user's to run.
- The engine imports no module. `incusos` and `cluster` are imported by `cmd/virga` and by tests only. A module never imports cobra. Task 4 adds the lint that enforces both.
- Operations and observers never use the incus-agent. Only the substrate and the diagnosis of a failure do, SPEC 7.2.
- The model holds no secrets: no keys, passwords or tokens, no recovery key of any kind, never an environment's client key.
- Only `--cluster <remote>` selects a real cluster. No environment variable does, and the Incus client's default remote is never used.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Exact values from the spec: a wait polls every 10 seconds, Incus serves the IncusOS API under `/os` on port 8443, a virtual node's fallback listener is on `:8445`, run logs are in `<state>/virga/runs/<id>/` where `<state>` is `$XDG_STATE_HOME` or `~/.local/state`, member statuses are `Online`, `Offline`, `Evacuated` and `Blocked`, formats are `csv`, `json`, `table`, `yaml` and `compact`.
- Code comments are one line. Doc comments end with a full stop (`godot`). Go easy on semicolons in docs.
- Commits follow `CONTRIBUTING.md`: `<package>: Change`, `go.mod: Add X` for `go.mod` and `go.sum` alone, `cmd/virga:` for the binary, `tests:` for `test/system/` and `test/models/`, `tools:` for `test/lint/`, `docs:` for `docs/`. Every commit passes `just check` and `just test`. Commit a package before the tests of another package that use it.
- Unit tests only where logic is pure or a fake HTTP server is enough. Anything that needs Incus is a system test in `test/system/`, behind the build tag `system`.
- Run `just fmt` before `just check`.
- A new dependency: `go get` it, write the code that uses it, run `go mod tidy`, then commit `go.mod` and `go.sum` alone first and the code after.

## Decisions this plan makes

The spec leaves these open. Each is recorded in SPEC.md by Task 11. Two corrections from this plan's review are in SPEC.md already: the lock is a profile, section 5.8, and when a route counts as not answering, section 6.2.

1. **`virga env` in this phase is `create`, `delete`, `list`, `show` and `unlock`.** `start`, `stop`, `rebuild` and `snapshot` come with phase 4, `reinstall`, `continue` and `shell` with phase 5.
2. **A wait's remedy comes with steps, in phase 3.** This phase builds the poll, the report on change, "waiting won't help", the deadline and the diagnosis.
3. **`virga <module> <check>` commands come with the module nouns, in phase 3.** Checks are evaluated by `virga status` here.
4. **What a module keeps, `user.virga.kept.<module>`, comes with the first step that keeps something,** in phase 3.
5. **A virtual node's server certificate isn't verified.** It doesn't exist before first boot and changes when the node joins a cluster, and the test LAN is a bridge on the host. A real cluster's certificate is verified as the Incus client does it: `shared/tls` pins the certificate stored for the remote, so a member reached at its own IP address verifies against that certificate and no hostname is compared.
6. **`--cluster` reads a real cluster without a topology.** The binary's topology describes its virtual cluster. A real cluster's topology comes with the adapter, phase 7.
7. **A real node's fallback listener is observed and never used as a route here.** The third route needs an earlier observation of where it listens, which an operation's recorded model gives from phase 3 on.
8. **A module is a struct value,** `incusos.Module{}`, as section 6.1 writes it. Section 10.1's `incusos.Module` is corrected.
9. **`virga status` exits 0 when it could observe,** whatever the checks say. A check's own command, in phase 3, is what exits 1.

## Before the first system test

The same three things as phase 1, which the user has done on this workstation: the `virga` remote, `VIRGA_POOL` if an existing pool is used, and `VIRGA_SECUREBOOT=true`. An executor asks when one is missing, it doesn't do them.

## Review Focus

1. **A secret in the output.** A server config key Incus itself hides, such as `network.ovn.client_key` or `acme.eab.hmac`, a provider's token, a pool, drive or encryption recovery key, the environment's client key. None may appear in a model, in `virga status --format json` or in `virga env show`. Tests in Tasks 1, 2, 4, 8 and 10.
2. **A node that accepts a connection and never answers,** as a paused machine does. An observation returns within seconds, records the node as unread with the reason, and still reads the others. Tests in Tasks 3 and 4.
3. **`--cluster` with a remote that doesn't exist, isn't HTTPS or logs in with OIDC.** The command refuses with exit code 2, names the remote, and reaches neither the default remote nor the `virga` host. Tests in Tasks 7 and 8.
4. **A lock that isn't a live local process:** a dead PID on this host, a holder on another host, text that isn't JSON. The first is taken over with a line saying so, the other two refuse and name `virga env unlock`, and none panics. Test in Task 6.
5. **A recorded model the binary can't read:** it names a module the binary lacks, or it is cut short. `model.Decode` returns an error that names the module, and never panics. Test in Task 1.

---

## File structure

| File | Responsibility |
|---|---|
| `model/model.go` | `Cluster`, `Node`, `Server`, `Member`, the parts |
| `model/json.go` | the one JSON document, `Decode`, `Load`, the codec |
| `model/check.go` | `Check`, `NamedCheck`, `WontRecover`, `Secret` |
| `module/module.go` | the `Module` interface, the optional interfaces, `Order`, `Codec` |
| `module/target.go` | `Target` and its connections |
| `module/observe.go` | the core observer and `Observe` |
| `internal/fake/node.go` | a fake node for unit tests: TLS, client certificate, Incus's envelope |
| `incusos/client.go` | a node's IncusOS API by three routes |
| `incusos/state.go` | the module's part and `From` |
| `incusos/module.go` | `Module`: observer, columns, diagnosis |
| `incusos/checks.go` | `Ready`, `NodeReady`, `Diagnosable`, `Trusted` |
| `cluster/state.go`, `cluster/module.go`, `cluster/checks.go` | the same for the cluster module |
| `substrate/project.go` | a project's profiles, the list of marked projects |
| `env/lock.go` | the lock |
| `env/env.go` | the schema check, `List` |
| `runtime/run.go` | a run: id, directory, log, events |
| `runtime/wait.go` | waits and the diagnosis |
| `runtime/target.go` | a `module.Target` from an environment or a remote |
| `cli/cli.go` | `Config`, `Run`, the root command, exit codes |
| `cli/format.go` | rendering through `shared/cmd`, columns |
| `cli/status.go`, `cli/model.go`, `cli/env.go`, `cli/release.go` | the commands |
| `virga.go` | `Setup` and `Run` |
| `cmd/virga/main.go` | the binary |
| `test/models/*.json` | recorded models, from virtual clusters only |
| `test/lint/engine-imports-no-module.sh` | the import rule |

---

### Task 1: the model

**Files:**
- Create: `model/model.go`, `model/json.go`, `model/check.go`
- Test: `model/model_test.go`
- Modify: `topology/topology.go` (JSON tags), `topology/topology_test.go`

**Interfaces:**
- Produces:

```go
package model

type MemberStatus string

const (
	Online    MemberStatus = "Online"
	Offline   MemberStatus = "Offline"
	Evacuated MemberStatus = "Evacuated"
	Blocked   MemberStatus = "Blocked"
)

type Cluster struct {
	Topology *topology.Topology `json:"topology,omitempty"`
	Nodes    map[string]Node    `json:"nodes"`
	Server   *Server            `json:"server,omitempty"`
	Members  map[string]Member  `json:"members"`
	// unexported: the parts by module name
}
type Node struct {
	Address string `json:"address"` // host:port of its Incus API
}
type Server struct {
	Version string            `json:"version"`
	Config  map[string]string `json:"config"`
}
type Member struct {
	Address       string       `json:"address"`
	Roles         []string     `json:"roles"`
	Status        MemberStatus `json:"status"`
	Message       string       `json:"message"`
	Architecture  string       `json:"architecture"`
	FailureDomain string       `json:"failure_domain"`
	Groups        []string     `json:"groups"`
}

func New() *Cluster                              // empty maps, no server
func (c *Cluster) SetPart(module string, part any)
func (c *Cluster) Part(module string) any        // panics, naming the module, when absent
func (c *Cluster) Modules() []string             // the parts' modules, sorted
func (c *Cluster) MarshalJSON() ([]byte, error)

type Codec map[string]func(data []byte) (any, error) // a module's name to the decoder of its part

func Decode(data []byte, codec Codec) (*Cluster, error)
func Load(path string, codec Codec) (*Cluster, error)

type Check func(c *Cluster) error
type NamedCheck struct {
	Name  string // "incusos.ready"
	Check Check
}

var ErrWontRecover = errors.New("waiting won't help")

func WontRecover(err error) error // errors.Is(result, ErrWontRecover), err's text kept
func Secret(key string) bool      // whether a config key holds a secret
```

Decisions:
- The document is `{"core": {...}, "<module>": <part>, ...}`: the four core fields under `core`, then each part under its module's name, modules sorted. A module can't be named `core`.
- `Decode` fails on a part whose module the codec lacks: `the recorded model has a part of module linstor, which this binary doesn't have`.
- A status Incus reports outside the four constants is kept as it is.
- `Secret` is true for the keys Incus hides, `cmd/incusd/daemon_config.go` at `b2f925d`: `acme.eab.hmac`, `acme.provider.environment`, `core.proxy_http`, `core.proxy_https`, `instances.tpm.platform_key`, `loki.auth.password`, `authorization.openfga.api.token`, `network.ovn.client_key`, `storage.linstor.client_key`, and any `logging.<name>.target.password`. It is also true when the key's last dotted segment, split on `_`, has the word `key`, `password`, `secret` or `token`, which covers a key a later Incus adds.
- `topology`'s structs get `json` tags equal to their `yaml` names, with the same `omitempty`, so a topology inside a model reads like its YAML.

- [ ] **Step 1: Write the failing tests.**

```go
// model/model_test.go
func TestDocumentRoundTrips(t *testing.T) {
	// c := New() with Topology Reference(), Nodes {"node-1": {"10.171.0.11:8443"}}, Server {"7.8", {"cluster.https_address": "x"}},
	// Members {"node-1": {Status: Online, Roles: ["database-leader"]}}, and SetPart("fake", &fakePart{N: 3}).
	// data := json.Marshal(c). Its top-level keys are exactly "core" and "fake".
	// Decode(data, Codec{"fake": decodeFake}), marshalled again, equals data byte for byte.
	// Part("fake").(*fakePart).N == 3, Modules() == ["fake"].
}
func TestEmptyModel(t *testing.T)            // New() marshals with "nodes": {} and "members": {}, and without "server" and "topology"
func TestDecodeRefuses(t *testing.T) {
	// a document with the part "linstor" and a codec without it: the error contains "linstor".
	// truncated JSON, `null`, `[]` and a document without "core": an error each, never a panic.
}
func TestPartPanicsWhenAbsent(t *testing.T)  // recover() gets a message that contains "linstor"
func TestWontRecover(t *testing.T)           // errors.Is(WontRecover(e), ErrWontRecover), and the text contains e's
func TestSecret(t *testing.T) {
	// true, each of Incus's hidden keys: acme.eab.hmac, acme.provider.environment, core.proxy_http, core.proxy_https,
	//        instances.tpm.platform_key, loki.auth.password, authorization.openfga.api.token, network.ovn.client_key,
	//        storage.linstor.client_key, logging.syslog01.target.password
	// true, by the word rule: oidc.client.secret, core.trust_password, acme.api_token
	// false: core.https_address, storage.linstor.controller_connection, network.ovn.northbound_connection,
	//        network.ovn.ca_cert, user.keyboard
}

// topology/topology_test.go
func TestJSONMatchesYAML(t *testing.T) {
	// json.Marshal(Reference()) has the keys "name", "nodes", "virtual" and "modules".
	// Unmarshalled into a Topology, its YAML() equals Reference().YAML().
}
```

- [ ] **Step 2: Run `go test ./model/ ./topology/`.** Expected: FAIL, `model` doesn't compile.
- [ ] **Step 3: Add the JSON tags to `topology/topology.go` and implement `model`.**
- [ ] **Step 4: Run `go test ./model/ ./topology/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `topology: Add JSON tags`, then `model: Add the core model, parts and checks`.

---

### Task 2: modules, the target and the core observer

**Files:**
- Create: `module/module.go`, `module/target.go`, `module/observe.go`, `internal/fake/node.go`
- Test: `module/module_test.go`, `module/observe_test.go` (both `package module_test`)

**Interfaces:**
- Consumes: `model` from Task 1.
- Produces:

```go
package module

type Module interface {
	Name() string
	Reads() []string // the modules whose parts it reads
	Observe(ctx context.Context, t *Target, c *model.Cluster) (part any, err error)
	DecodePart(data []byte) (any, error)
	Checks() []model.NamedCheck // what virga status evaluates
}

// Optional.
type Diagnoser interface {
	Diagnose(ctx context.Context, t *Target, c *model.Cluster, node string) Diagnosis
}
type Diagnosis struct {
	Lines    []string
	Answered bool // the node answered this module on some route
}
type StatusColumns interface {
	StatusColumns() []Column
}
type Column struct {
	Header string
	Value  func(c *model.Cluster, node string) string
}

func Order(modules []Module) ([]Module, error)
func Codec(modules []Module) model.Codec
func Observe(ctx context.Context, t *Target, modules []Module) (*model.Cluster, error)

// Target is the cluster a module reaches: an environment's nodes or a real cluster behind an Incus remote.
type Target struct {
	Name              string             // the environment's name or the remote's
	Virtual           bool
	Topology          *topology.Topology // nil for a real cluster
	Addresses         map[string]string  // node to host:port. An environment's nodes, empty for a real cluster.
	Entries           []string           // a real cluster's URLs, tried in order. Empty for an environment.
	ClientCertificate string             // PEM
	ClientKey         string             // PEM
	ServerCertificate string             // PEM every server is pinned to. "" verifies with the system's roots.
	Insecure          bool               // skips verification. Environments only.
	Wrap              func(http.RoundTripper) http.RoundTripper // the run's request log. nil leaves transports alone.
}

var ErrNoCluster = errors.New("no cluster is formed")

func (t *Target) Incus(ctx context.Context, url string) (incus.InstanceServer, error) // one server's own Incus API
func (t *Target) Cluster(ctx context.Context, c *model.Cluster) (incus.InstanceServer, error)
func (t *Target) HTTPClient() (*http.Client, error)
func (t *Target) Fingerprint() (string, error) // hex SHA-256 of the client certificate's DER
```

```go
package fake

func NewNode(t testing.TB) *Node // a TLS server on 127.0.0.1 that asks for a client certificate, closed with the test
func (n *Node) Addr() string     // host:port
func (n *Node) URL() string      // https://host:port
func (n *Node) Certificate() string // its server certificate, PEM
func (n *Node) Handle(path string, metadata any) // GET path answers 200 with metadata in Incus's response envelope
func (n *Node) HandleFunc(path string, fn func(r *http.Request) (status int, metadata any)) // any method. From 400 up, metadata is the error text.
func (n *Node) Requests() []string // "GET /os/1.0?target=node-2", in order
func (n *Node) Peer() string       // fingerprint of the last client certificate it saw
func (n *Node) Stop()              // refuses connections from now on
func ClientCertificate(t testing.TB) (cert, key string) // PEM, from shared/tls.GenerateMemCert
func Stalled(t testing.TB) string  // host:port of a listener that accepts and never answers
```

Decisions:
- `Order` repeatedly takes the first module in list order whose reads are all placed. Errors: a read no listed module has (`module b reads x, which the module list lacks`), a name listed twice, a cycle, a module named `core` or `""`.
- `Observe` orders the modules itself, runs the core observer, then each module's `Observe` with the model built so far and sets its part. A module's error is returned with the module's name. A source that doesn't answer is never an error, SPEC 5.5.
- The core observer asks its candidates in order for `GET /1.0`: a real cluster's `Entries`, then every address in `Addresses` by node name. A candidate that doesn't answer, or answers unclustered, is passed over. From the first that answers with `environment.server_clustered` it takes `Server` (`server_version` and the config without the keys `model.Secret` names) and `Members` from `GET /1.0/cluster/members`, a member's address being the host and port of its URL.
- `Nodes` are the target's `Addresses` and every member not among them. A real target whose first answering entry is unclustered, with none clustered, is one node, named by that server's `server_name`, at that entry's host and port.
- An environment where no candidate answers gives a model with nodes and no members. A real cluster where none answers is an error that names the remote.
- `Target.Incus` connects with `incus.ConnectIncusWithContext` and the target's TLS fields, and passes `Wrap` through `ConnectionArgs.TransportWrapper`. `Target.Cluster` returns `ErrNoCluster` when `c.Server` is nil. Otherwise it connects to the first of `Entries` that answers, or for an environment to the first member by name that is `Online`.
- `ServerCertificate` is pinned the way the Incus client pins a remote's certificate: `Incus` passes it as `TLSServerCert`, and `HTTPClient` builds its TLS configuration with `shared/tls.GetTLSConfigMem`. The certificate is matched as itself, so a member reached at its IP address verifies and no hostname is compared.
- `HTTPClient` dials within 5 seconds and gives a request 30 seconds. Both are unexported package variables so tests shorten them.
- `fake` imports nothing of Virga's, so every package's tests can use it. An unhandled path answers 404 in the envelope. A test's `GET /1.0` metadata is an `api.Server` with the `api_extensions` the Incus client asks for.

- [ ] **Step 1: Write the failing tests.**

```go
// module/module_test.go
func TestOrder(t *testing.T) {
	// [b reads a, a, c]          -> [a, b, c]
	// [a, b, c], no reads        -> [a, b, c]
	// [c reads b, b reads a, a]  -> [a, b, c]
	// [a reads x]                -> error contains "a" and "x"
	// [a reads b, b reads a]     -> error contains "cycle"
	// [a, a]                     -> error contains "twice"
	// a module named "core"      -> error
}
func TestCodec(t *testing.T) // Codec([a, b]) has exactly the keys "a" and "b", each calling its module's DecodePart

// module/observe_test.go
func TestObserveRunsInOrder(t *testing.T) {
	// modules [b reads a, a], an environment target whose three nodes are stopped fakes.
	// a's Observe runs first and b's Observe finds a's part in the model it is given.
	// The model has both parts, the topology's three nodes, Server nil and no members.
}
func TestCoreObserverReadsACluster(t *testing.T) {
	// three fakes. GET /1.0: server_clustered true, server_name node-N, server_version "7.8", config
	//   {"cluster.https_address": <addr>, "network.ovn.client_key": "PRIVATE", "storage.linstor.controller_connection": "10.0.0.9"}.
	// GET /1.0/cluster/members: node-1 Online [database-leader], node-2 Online [database], node-3 Offline with the message "no heartbeat",
	//   each with its fake's URL, architecture x86_64, failure_domain default, groups [default].
	// Environment target with the three addresses:
	// Server.Version == "7.8". Server.Config has the controller connection and no client key.
	// Members["node-3"] is {Status: model.Offline, Message: "no heartbeat"}. Members["node-1"].Address == its fake's Addr().
	// json.Marshal(the model) doesn't contain "PRIVATE".
}
func TestCoreObserverSkipsADeadNode(t *testing.T) // node-1 stopped: the members come from node-2, within 10 s
func TestCoreObserverUnclustered(t *testing.T)    // server_clustered false on every node: Server nil, no members, three nodes
func TestCoreObserverRealCluster(t *testing.T) {
	// Target{Name: "home", Entries: [node-1's URL]}: the nodes are the three members at their URLs' addresses, Topology nil.
	// Entries of all three URLs with node-1 stopped: the same model, read from node-2.
	// With every entry stopped: an error that contains "home".
	// With one unclustered entry named "solo": one node "solo" at the entry's address.
}
func TestCoreObserverMixed(t *testing.T) {
	// an environment target. node-1 answers server_clustered false, node-2 and node-3 are clustered and list each other as members.
	// Server and Members come from node-2. Nodes has all three, and Members has no "node-1".
}
func TestObserveOnlyReads(t *testing.T)              // every request the fakes saw starts with "GET "
func TestTargetPresentsItsCertificate(t *testing.T)  // the fake's Peer() == Target.Fingerprint()
func TestTargetPinsTheServerCertificate(t *testing.T) {
	// ServerCertificate is the fake's Certificate(), Insecure false, the fake reached at 127.0.0.1:
	// Incus(url).GetServer() and HTTPClient().Get(url + "/1.0") both succeed.
	// With a second fake's certificate pinned instead, both fail.
}
```

- [ ] **Step 2: Run `go test ./module/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `internal/fake`, then `module`.**
- [ ] **Step 4: Run `go test ./module/ ./internal/...`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `internal/fake: Add a fake node for unit tests`, then `module: Add the module interface, the target and the core observer`.

---

### Task 3: a node's IncusOS API by three routes

**Files:**
- Create: `incusos/client.go`
- Test: `incusos/client_test.go` (`package incusos_test`)

**Interfaces:**
- Consumes: `module.Target`, `fake`.
- Produces:

```go
package incusos

type Route string

const (
	RouteDirect   Route = "direct"   // the node's own address, /os
	RouteMember   Route = "member"   // another member, /os with ?target=
	RouteFallback Route = "fallback" // the node's fallback listener
)

type Endpoint struct {
	Name     string   // the node's member name, for ?target=
	Address  string   // host:port of its Incus API
	Via      []string // other members' host:port, tried in order. Empty when the node isn't a member.
	Fallback string   // host:port of its fallback listener, "" when unknown
}

func NewClient(t *module.Target, e Endpoint) (*Client, error)
func (c *Client) Get(ctx context.Context, path string, out any) error // path is "/1.0/system/update"
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error
func (c *Client) Route() Route // the route that answered last, "" before any answer
func (c *Client) Journal(ctx context.Context, unit string, entries int) ([]string, error)
```

Decisions:
- Every route requests `https://<host:port>/os<path>`. The fallback listener serves the same paths with or without `/os`, checked in `incus-osd` at `f64ffc4`.
- `Get` tries direct, then each `Via` with `?target=<Name>`, then `Fallback`, and stops at the first that answers.
- A route didn't answer when the request failed before a response, or the response was 502 or 503: Incus that is starting answers 503, and Incus's proxy answers 502 when incus-osd is down. Any other status is the node's answer, and an error status is returned as an error without trying another route.
- On the member route a 500 is no answer either: Incus answers 500 when the forwarding member can't reach the target. On the direct and the fallback routes a 500 stays the node's answer.
- When no route answers, the error lists each route tried with its reason.
- `Do` with a method other than `GET` goes on the route that last answered and on no other. With none known it sends `GET /1.0` first. A change is never sent twice.
- Responses are Incus's `api.Response` envelope, as `install/api.go` reads them.
- `Journal` is `GET /1.0/debug/log?unit=<unit>&boot=0&entries=<n>` and returns each entry's `MESSAGE`.
- `install`'s own small client stays as it is: the engine can't import a module.

- [ ] **Step 1: Write the failing tests.**

```go
func TestDirectRoute(t *testing.T)   // the node answers /os/1.0: Get decodes the metadata, Route() == RouteDirect
func TestMemberRoute(t *testing.T) {
	// the node answers 503 on /os/1.0, the fake in Via answers.
	// The member's Requests() == ["GET /os/1.0?target=node-2"], Route() == RouteMember.
}
func TestFallbackRoute(t *testing.T) // node stopped, no Via, Fallback is a second fake: it saw "GET /os/1.0", Route() == RouteFallback
func TestMemberCannotForward(t *testing.T) {
	// node stopped, the fake in Via answers 500 "failed to connect to target", Fallback is a third fake that answers:
	// Get succeeds and Route() == RouteFallback.
	// Without a Fallback: the error contains "member" and "failed to connect to target", Route() == "".
}
func TestNoRoute(t *testing.T)       // node and fallback stopped: the error contains "direct" and "fallback", Route() == ""
func TestAnErrorIsAnAnswer(t *testing.T) {
	// the node answers 404 "not found" in the envelope: Get returns an error containing "not found",
	// Route() == RouteDirect, and the fake in Via saw no request.
}
func TestWritesStayOnTheRoute(t *testing.T) {
	// Do(PUT, "/1.0/system/fallback-listener", body) on a fresh client:
	// the node saw "GET /os/1.0" then "PUT /os/1.0/system/fallback-listener", and the body arrived.
	// With the node stopped after a Get: Do(POST) fails, and the fakes in Via and Fallback saw no POST.
}
func TestStalledNode(t *testing.T)   // Address is fake.Stalled, the timeouts shortened to 200 ms: an error within 2 s
func TestJournal(t *testing.T) {
	// GET /os/1.0/debug/log answers [{"MESSAGE": "a"}, {"MESSAGE": "b"}]:
	// Journal(ctx, "incus-osd", 20) == ["a", "b"], and the request was "GET /os/1.0/debug/log?boot=0&entries=20&unit=incus-osd".
}
```

- [ ] **Step 2: Run `go test ./incusos/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement `incusos/client.go`.**
- [ ] **Step 4: Run `go test ./incusos/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `incusos: Add a client that reaches a node by three routes`.

---

### Task 4: the incusos module

**Files:**
- Create: `incusos/state.go`, `incusos/module.go`, `incusos/checks.go`, `test/lint/engine-imports-no-module.sh`
- Test: `incusos/module_test.go`, `incusos/checks_test.go` (`package incusos_test`)

**Interfaces:**
- Consumes: Tasks 1 to 3.
- Produces:

```go
type Module struct{}

var _ module.Module        = Module{}
var _ module.Diagnoser     = Module{}
var _ module.StatusColumns = Module{}

func (Module) Name() string    // "incusos"
func (Module) Reads() []string // nil

type State struct {
	Virtual bool            `json:"virtual"` // the nodes are an environment's machines
	Client  string          `json:"client"`  // fingerprint of the certificate the observation used
	Nodes   map[string]Node `json:"nodes"`
}
type Node struct {
	Unread       string                 `json:"unread,omitempty"` // why the node couldn't be read
	Route        Route                  `json:"route,omitempty"`
	Release      string                 `json:"release"`
	NextRelease  string                 `json:"next_release"`
	Ready        bool                   `json:"ready"`
	Uptime       int64                  `json:"uptime"` // seconds
	Update       Update                 `json:"update"`
	Provider     Provider               `json:"provider"`
	Applications map[string]Application `json:"applications"`
	Drives       []Drive                `json:"drives"`
	Pools        []Pool                 `json:"pools"`
	Security     Security               `json:"security"`
	Fallback     Fallback               `json:"fallback"`
}
type Update struct {
	Channel        string    `json:"channel"`
	CheckFrequency string    `json:"check_frequency"`
	Status         string    `json:"status"`
	LastCheck      time.Time `json:"last_check"`
	NeedsReboot    bool      `json:"needs_reboot"`
}
type Provider struct {
	Name   string            `json:"name"`
	Config map[string]string `json:"config"`
}
type Application struct {
	Version         string `json:"version"`
	FriendlyVersion string `json:"friendly_version"`
	Pinned          bool   `json:"pinned"`
}
type Drive struct {
	ID         string `json:"id"`
	Boot       bool   `json:"boot"`
	MemberPool string `json:"member_pool"`
}
type Pool struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Drives  []string `json:"drives"`
	Volumes []string `json:"volumes"`
}
type Security struct {
	SecureBoot bool   `json:"secure_boot"`
	TPM        string `json:"tpm"`
	Trusted    bool   `json:"trusted"`
	Status     string `json:"status"`
}
type Fallback struct {
	Active     bool     `json:"active"`
	Address    string   `json:"address"`
	Persistent bool     `json:"persistent"`
	Trusted    []string `json:"trusted"` // fingerprints
}

func From(c *model.Cluster) *State

var Ready model.Check       // incusos.ready: every node was read and reports system_is_ready
func NodeReady(node string) model.Check
var Diagnosable model.Check // incusos.diagnosable: every node's fallback listener has a fixed port and trusts State.Client
var Trusted model.Check     // incusos.trusted: every node's security state is what its kind of cluster should report
```

Decisions:
- The observer reads every node of `c.Nodes` in parallel, each with a client whose `Via` is the other members that are `Online` when the node is a member, and whose `Fallback` is the node's host with `:8445` on a virtual cluster and `""` on a real one.
- The endpoints are the ones of SPEC 6.2's table, decoded into the types of `incus-osd/api`: `/1.0`, `/1.0/system/update`, `/1.0/system/provider`, `/1.0/applications` and each `/1.0/applications/<name>`, `/1.0/system/storage`, `/1.0/system/security`, `/1.0/system/fallback-listener`.
- A node is read whole or not at all. Any request that fails makes it unread with that reason, and `Route` keeps the route that answered before it.
- Never kept: the security state's `pool_recovery_keys` and `drive_recovery_keys`, its config's `encryption_recovery_keys`, and a provider config key `model.Secret` names. A trusted certificate is kept as its fingerprint.
- `Ready` and `NodeReady` report `<node> doesn't answer: <reason>` for an unread node and `<node> isn't ready yet` otherwise. A node that isn't in the model fails `NodeReady` by name.
- `Diagnosable` reports `<node>'s fallback listener is on a random port` when `Address` is empty, and `<node>'s fallback listener doesn't trust the certificate Virga uses` otherwise.
- `Trusted`: on a real cluster every node's `Trusted` is true. On a virtual one every issue in `Status`, split on `", "`, is `using swtpm` or `incus-agent is/was fully enabled`, SPEC 7.2. An unread node satisfies none of the three checks.
- `Checks()` returns `incusos.ready`, `incusos.diagnosable` and `incusos.trusted`, in that order.
- `StatusColumns()`: `RELEASE`, `NEXT` (`-` when empty), `READY` (`yes`, `no`, or `no answer` when unread), `ROUTE`, `FALLBACK` (the address or `random port`, followed by ` untrusted` when it doesn't trust `Client`). An unread node shows `-` in every column but `READY`.
- `Diagnose` builds the node's client from the model it is given and reports `answers on its IncusOS API by the <route> route` or `doesn't answer on its IncusOS API: <reason>`, and, only when a route answered, the last 20 entries of the units `incus-osd` and `incus` under the lines `incus-osd journal:` and `incus journal:`. `Answered` is whether a route answered.
- The lint script fails when a package outside `incusos`, `cluster`, `linstor`, `ovn`, `cmd/virga` and `test/` imports one of those four, or when one of the four imports `github.com/spf13/cobra`. It reads `go list -f '{{.ImportPath}} {{join .Imports " "}}' ./...`, which leaves test imports out.

- [ ] **Step 1: Write the failing tests.** A helper `installedNode(t) *fake.Node` answers every endpoint as a node phase 1 installed:

```go
// os_version "202612151427", os_version_next "", system_is_ready true, uptime 300
// update:   channel "virga-pinned", check_frequency "never"
// provider: name "images", config {"server_url": "http://10.171.0.1:40000/os", "server_token": "PRIVATE"}
// applications: incus at version "202612151427"
// storage:  drives scsi-0QEMU_QEMU_HARDDISK_incus_root {boot true, member_pool "local"} and
//           scsi-0QEMU_QEMU_HARDDISK_incus_data {boot false, member_pool ""}, the pool "local" of type "zfs-raid0"
// security: secure_boot_enabled true, tpm_status "swtpm", system_state_is_trusted false,
//           system_state_status "using swtpm, incus-agent is/was fully enabled", and three planted markers:
//           state.pool_recovery_keys {"local": "RECOVERY-POOL"}, state.drive_recovery_keys {"root": "RECOVERY-DRIVE"},
//           config.encryption_recovery_keys ["RECOVERY-CONFIG"]
// fallback: listen_address ":8445", persistent false, active false, trusted_client_certificates [the target's certificate]

func TestObserveInstalledNode(t *testing.T) {
	// n := From(c).Nodes["node-1"]: Unread "", Route direct, Release "202612151427", Ready, Uptime 300,
	// Update.Channel "virga-pinned", Applications["incus"].Version "202612151427", two drives as given,
	// Security.TPM "swtpm", Fallback.Address ":8445", Fallback.Trusted == [Target.Fingerprint()].
	// State.Virtual is true and State.Client == Target.Fingerprint().
	// json.Marshal(the part) contains neither "RECOVERY" nor "PRIVATE".
}
func TestObserveUnreadNode(t *testing.T) {
	// three nodes, node-2 is fake.Stalled with the timeouts at 200 ms.
	// node-2's Unread contains "direct", nodes 1 and 3 are read, and Observe returned within 5 s.
}
func TestObserveHalfRead(t *testing.T) // /os/1.0/system/storage answers 500 "boom": Unread contains "boom", Route is direct
func TestPartRoundTrips(t *testing.T)  // DecodePart(json.Marshal(part)), marshalled again, equals the first bytes
func TestReady(t *testing.T) {
	// holds on the fixture's model. With Ready false: the error contains "node-1 isn't ready yet".
	// With Unread "connection refused": the error contains "node-1 doesn't answer: connection refused".
}
func TestNodeReady(t *testing.T)   // NodeReady("node-9") on the fixture's model: an error that contains "node-9"
func TestDiagnosable(t *testing.T) {
	// holds on the fixture. Address "": "random port". Trusted without Client: "doesn't trust". Unread: fails.
}
func TestTrusted(t *testing.T) {
	// Virtual, "using swtpm, incus-agent is/was fully enabled":  holds
	// Virtual, "using swtpm, Secure Boot is disabled":           fails, contains "Secure Boot is disabled"
	// real, Trusted true:                                        holds
	// real, Trusted false, "using swtpm":                        fails, contains "using swtpm"
}
func TestStatusColumns(t *testing.T) // the fixture's row is ["202612151427", "-", "yes", "direct", ":8445"], an unread node's ["-", "-", "no answer", "-", "-"]
func TestDiagnose(t *testing.T) {
	// the fixture with a journal per unit: Lines contain "direct", "incus-osd journal:" and the last entry of each unit. Answered is true.
	// A stopped node: Answered is false and one line contains "doesn't answer".
}
```

- [ ] **Step 2: Run `go test ./incusos/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement the three files.**
- [ ] **Step 4: Write `test/lint/engine-imports-no-module.sh`,** in the style of its neighbours, and check it fails with a temporary `import _ "hosaka.cc/virga/incusos"` in `model/model.go`.
- [ ] **Step 5: Run `go test ./incusos/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 6: Commit** `incusos: Add the module's observer and checks`, then `tools: Check that the engine imports no module`.

---

### Task 5: the cluster module

**Files:**
- Create: `cluster/state.go`, `cluster/module.go`, `cluster/checks.go`
- Test: `cluster/module_test.go`, `cluster/checks_test.go` (`package cluster_test`)

**Interfaces:**
- Consumes: Tasks 1 and 2.
- Produces:

```go
package cluster

const (
	Online    = model.Online
	Offline   = model.Offline
	Evacuated = model.Evacuated
	Blocked   = model.Blocked
)

type Module struct{}

var _ module.Module        = Module{}
var _ module.Diagnoser     = Module{}
var _ module.StatusColumns = Module{}

func (Module) Name() string    // "cluster"
func (Module) Reads() []string // nil

type State struct {
	Unread    string                    `json:"unread,omitempty"` // why the cluster's lists couldn't be read
	Nodes     map[string]Node           `json:"nodes"`
	Instances []Instance                `json:"instances"`
	Pools     map[string]map[string]Pool `json:"pools"` // pool, then member
}
type Node struct {
	Answers   bool   `json:"answers"`   // something accepts a connection at its address
	Clustered bool   `json:"clustered"` // its own GET /1.0 says so
	Unread    string `json:"unread,omitempty"`
}
type Instance struct {
	Project             string `json:"project"`
	Name                string `json:"name"`
	Type                string `json:"type"`
	Member              string `json:"member"`
	Status              string `json:"status"`
	Evacuate            string `json:"evacuate"`              // cluster.evacuate
	StopPriority        string `json:"stop_priority"`         // boot.stop.priority
	AutostartPriority   string `json:"autostart_priority"`    // boot.autostart.priority
	HostShutdownTimeout string `json:"host_shutdown_timeout"` // boot.host_shutdown_timeout
}
type Pool struct {
	Status string `json:"status"`
	Unread string `json:"unread,omitempty"`
}

func From(c *model.Cluster) *State

var Healthy model.Check // cluster.healthy
func MemberIs(member string, status model.MemberStatus) model.Check
```

Decisions:
- Per node of `c.Nodes`, in parallel: a TCP connection to its address within 5 seconds sets `Answers`, then the node's own `GET /1.0` through `Target.Incus` sets `Clustered`. A failed request leaves `Unread` with the reason.
- When `c.Server` is set, through `Target.Cluster`: `GetInstancesAllProjects`, the four keys read from each instance's expanded config, and for every pool name and every member `UseTarget(member).GetStoragePool(pool)`. A member that doesn't answer for a pool leaves that entry's `Unread`. A failed list leaves the state's `Unread`.
- With no cluster formed, `Instances` and `Pools` are empty and `Unread` stays empty.
- `Healthy` fails with `no cluster is formed` when `c.Server` is nil. Otherwise it holds when the part was read, every member is `Online` and every pool is `Created` on every member. Its error lists every failure, `node-3 is Offline: no heartbeat` and `pool data is Pending on node-2`.
- `MemberIs` reports `node-1 is Online, not Offline`, and `node-1 isn't a member` when it is missing.
- `Checks()` returns `cluster.healthy`.
- `StatusColumns()`: `ANSWERS` (`yes` or `no`) and `CLUSTERED` (`yes`, `no`, or `-` when the node is unread).
- `Diagnose` asks the node's own Incus API: `its Incus doesn't answer: <reason>`, or `its Incus answers and isn't clustered`, or `sees node-1 Online, node-2 Offline`, `its roles: database-leader`, and `pool data: Created` for each pool on it. `Answered` is whether Incus answered.

- [ ] **Step 1: Write the failing tests.** A helper `threeMembers(t)` returns three fakes that answer as in Task 2's `TestCoreObserverReadsACluster`, plus `GET /1.0/instances` with the instance `default/web` on node-1, `Running`, expanded config `{"cluster.evacuate": "migrate", "boot.stop.priority": "10"}`, `GET /1.0/storage-pools` with `data`, and `GET /1.0/storage-pools/data` answering `Created`.

```go
func TestObserveCluster(t *testing.T) {
	// s := From(c). s.Nodes has three entries with Answers and Clustered true.
	// s.Instances == [{Project "default", Name "web", Member "node-1", Status "Running", Evacuate "migrate", StopPriority "10"}].
	// s.Pools["data"]["node-2"].Status == "Created". The fakes saw GET /1.0/storage-pools/data?target=node-2.
}
func TestObserveUnclustered(t *testing.T) // one fake with server_clustered false: Answers true, Clustered false, no instances, no pools, Unread ""
func TestObserveDeadNode(t *testing.T)    // node-3 stopped: its Answers is false and its Unread is set, the other two are read
func TestPartRoundTrips(t *testing.T)
func TestHealthy(t *testing.T) {
	// a model built in Go with three Online members and data Created everywhere:  holds
	// Server nil:                                                                 "no cluster is formed"
	// node-3 Offline with "no heartbeat":                                         contains "node-3 is Offline: no heartbeat"
	// data Pending on node-2:                                                     contains "pool data is Pending on node-2"
	// State.Unread set:                                                           fails with it
}
func TestMemberIs(t *testing.T)   // holds for ("node-1", Online). ("node-1", Offline): "node-1 is Online, not Offline". ("node-9", Online): "isn't a member".
func TestDiagnose(t *testing.T)   // a member: Lines contain "sees node-1 Online" and "pool data: Created". A stopped fake: Answered false.
```

- [ ] **Step 2: Run `go test ./cluster/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement the three files.**
- [ ] **Step 4: Run `go test ./cluster/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `cluster: Add the module's observer and checks`.

---

### Task 6: the schema check and the lock

**Files:**
- Create: `env/lock.go`
- Modify: `env/env.go`, `substrate/project.go`
- Test: `env/lock_test.go` (unit), `test/system/lock_test.go`

**Interfaces:**
- Produces:

```go
package substrate

func (p *Project) CreateProfile(name string, config map[string]string) (created bool, err error) // false when the project already has it
func (p *Project) ProfileConfig(name string) (config map[string]string, found bool, err error)
func (p *Project) DeleteProfile(name string) error // a missing profile is fine
func (h *Host) Projects() ([]*Project, error)      // the projects that carry Virga's mark
```

```go
package env

type Holder struct {
	Host    string    `json:"host"`
	PID     int       `json:"pid"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

var ErrLocked = errors.New("the environment is in use")
var ErrSchema = errors.New("the environment's schema isn't the one this Virga reads")

func (e *Env) Lock(command string) (takenFrom *Holder, err error) // takenFrom is the dead holder whose lock was taken over
func (e *Env) Unlock() error                                      // releases the lock when this process holds it, else does nothing
func ForceUnlock(h *substrate.Host, name string) (*Holder, error) // virga env unlock. nil when it wasn't locked.

type Summary struct {
	Name, Release, Schema, Subnet string
	Nodes                         int
	Holder                        *Holder
}

func List(h *substrate.Host) ([]Summary, error) // by name
```

`Spec` gains `Command string`, and `Env` gains `Holder *Holder`, what `Open` read.

Decisions:
- The lock is the profile `virga-lock` in the environment's project, with a `Holder` as JSON under its config key `user.virga.holder`, SPEC 5.8. It is not a project key: Incus checks a project update's ETag outside the transaction that writes it, so two updates with one ETag can both succeed.
- Taking the lock is `CreateProfile`, which Incus does once per name inside the write's transaction. `CreateProfile` tells "already there" by reading the profile after a create that failed, since Incus reports that case as a plain error, a 500 with `The profile already exists`.
- When that read finds no profile, the holder released the lock between the create and the read. `CreateProfile` then creates once more, and only a second failure with still no profile returns the create's error. No test can force that window, so a reviewer reads this path.
- When the profile is already there, its holder decides. This host and this PID: the lock is this process's own, and `Lock` succeeds. This host and a PID that no longer exists, `syscall.Kill(pid, 0)` returning `ESRCH`: `Lock` deletes the profile, creates it again, and returns the old holder as `takenFrom`. When that second create finds a profile, another process took it first and the result is `ErrLocked`. The takeover is best effort, two processes that both see the dead holder can each delete the other's lock.
- Any other holder is `ErrLocked`, wrapped as `environment <name> is in use by <command> (pid <pid> on <host>, since <started>). When that process is gone, run: virga env unlock <name>`. A value that isn't a `Holder`, or a profile without the key, is reported as held by an unknown holder, with the same advice.
- `Unlock` reads the profile and deletes it when its holder is this process. `ForceUnlock` deletes it whoever holds it.
- `Create` with a `Command` takes the lock as soon as the project exists, before the bridge and the machines. A lock that fails there returns its error and leaves the project alone.
- `Delete` takes the lock under the same rules, with the command `delete`, and refuses with `ErrLocked` when it can't. A missing project is still fine.
- `DeleteProject` deletes the project's profiles other than `default` before the project itself, because Incus only deletes an empty project.
- `Open` fails with `ErrSchema` when `user.virga.schema` isn't `"1"`: `environment <name> has schema <n>, this Virga reads 1. Delete it with virga env delete <name> and create it again`. The schema stays `"1"`, no key changed.
- `List` reads only the keys and the lock's profile, so it lists an environment `Open` would refuse.

- [ ] **Step 1: Write the failing unit test** in `env/lock_test.go`, against the unexported decision function:

```go
// decide judges the holder of a lock that exists. Exactly one of its results is set.
// func decide(raw string, host string, pid int, alive func(pid int) bool) (ours bool, takenFrom *Holder, held *Holder)
func TestDecide(t *testing.T) {
	// {host: "here", pid: 7}, we are here/7  -> ours
	// {host: "here", pid: 8}, 8 not alive    -> takenFrom pid 8
	// {host: "here", pid: 8}, 8 alive        -> held by pid 8
	// {host: "elsewhere", pid: 8}            -> held, alive is never asked
	// "not json" and ""                      -> held by an unknown holder, no panic
}
```

- [ ] **Step 2: Write the failing system tests** in `test/system/lock_test.go`. No machine is started, so they take seconds.

```go
func TestEnvLock(t *testing.T) {
	// e := Create with Command "test". The project has the profile virga-lock, and its user.virga.holder names this host and os.Getpid().
	// A second handle, Open(name): its Holder is that one, and its Lock("again") succeeds, the lock is ours.
	// Through the raw client set the holder to {host: "elsewhere", pid: 1}: Lock is ErrLocked, the text has "elsewhere" and "virga env unlock".
	// Set it to {host: <this host>, pid: <a PID that doesn't exist>}: Lock succeeds, takenFrom has that PID, and the profile names us.
	// Set it to "garbage": Lock is ErrLocked. Delete is ErrLocked and the project still exists.
	// ForceUnlock returns no error and the profile is gone. Unlock on an unlocked environment does nothing.
	// Lock again, then Delete: it succeeds while we hold the lock, and neither the project nor its profile is left.
}
func TestEnvLockRace(t *testing.T) {
	// an unlocked environment. Eight goroutines call Project.CreateProfile("virga-lock", ...) at once:
	// exactly one gets created true, and the other seven get false without an error.
	// Twenty rounds, the profile deleted between them.
}
func TestEnvSchema(t *testing.T) {
	// set user.virga.schema to "99" through the raw client: Open is ErrSchema and names "virga env delete".
	// List still has the environment, with Schema "99".
}
```

- [ ] **Step 3: Run `go test ./env/` and `just system -run 'EnvLock|EnvSchema'`.** Expected: FAIL, doesn't compile.
- [ ] **Step 4: Implement** the substrate's methods, `env/lock.go` and the changes to `env/env.go`.
- [ ] **Step 5: Run `go test ./env/ ./substrate/`, `just system -run 'Env'`, then `just fmt && just check`.** Expected: PASS, exit 0. `-run Env` includes phase 1's environment tests, which must still pass.
- [ ] **Step 6: Commit** `substrate: Add a project's profiles and the list of marked projects`, `env: Add the schema check and the lock`, then `tests: Add system tests for the lock and the schema`.

---

### Task 7: runs, waits and the diagnosis

**Files:**
- Create: `runtime/run.go`, `runtime/wait.go`, `runtime/target.go`
- Test: `runtime/run_test.go`, `runtime/wait_test.go`, `runtime/target_test.go` (`package runtime_test`)

**Interfaces:**
- Consumes: Tasks 1, 2 and 6.
- Produces:

```go
package runtime

func StateDir() string // $XDG_STATE_HOME or ~/.local/state, then /virga

// Machine is what the diagnosis reads of a virtual node no API route reaches. *substrate.Machine satisfies it.
type Machine interface {
	AgentReady() (bool, error)
	ConsoleLog() (string, error)
	Exec(ctx context.Context, argv ...string) (string, error)
}

type Options struct {
	StateDir string // "" is StateDir()
	Out      io.Writer
	JSON     bool // events as JSON lines
	Target   *module.Target
	Modules  []module.Module
	Machine  func(node string) Machine // nil for a real cluster
}

type Run struct {
	ID  string // 20261219-101530-1a2b3c4d
	Dir string // <state>/virga/runs/<ID>
}

func Start(o Options) (*Run, error) // makes Dir, opens Dir/log, sets Target.Wrap to the request log
func (r *Run) Close() error
func (r *Run) Observe(ctx context.Context) (*model.Cluster, error)
func (r *Run) Wait(ctx context.Context, w Wait) error
func (r *Run) Diagnose(ctx context.Context, c *model.Cluster)
func (r *Run) Lines(kind string) io.Writer // each line written becomes an event of that kind

type Wait struct {
	Name     string
	Check    model.Check
	Deadline time.Duration
}

var ErrTimeout = errors.New("the wait's deadline passed")

type Event struct {
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`   // "wait", "diagnosis", or what Lines was given
	Name    string    `json:"name,omitempty"`
	Status  string    `json:"status,omitempty"` // "waiting", "done", "failed"
	Message string    `json:"message,omitempty"`
}

func ForEnv(e *env.Env) *module.Target
func ForRemote(conf *cliconfig.Config, remote string) (*module.Target, error)
```

Decisions:
- A run's ID is the UTC start time as `20060102-150405`, a dash and eight random hex digits, so IDs sort by time.
- An event prints as `<kind> <name>: <status>, <message>`, without the parts that are empty, or as one JSON object a line with `JSON`. Every event also goes to `Dir/log` with its time.
- Every line of the log starts with its time in UTC as RFC 3339, one token without a space, `2026-12-19T10:15:30Z`, then one space. Task 11 greps on that.
- The log gets one line per API request, `2026-12-19T10:15:30Z GET https://10.171.0.11:8443/1.0 200 12ms`, or the error in place of the status, and never a body: `GET /1.0/system/security` answers with recovery keys. It gets every agent command with its full output.
- `Wait` observes and evaluates the check at once and then every 10 seconds, an unexported variable. It prints `waiting` with the check's report whenever that differs from the last one printed, and `done` when the check holds.
- A report that `errors.Is` `model.ErrWontRecover` fails the wait at once, with `failed` and the reason and no diagnosis.
- At the deadline it prints `failed, not within <deadline>`, calls `Diagnose` with the last model, prints `log: <Dir>/log`, and returns an error that wraps `ErrTimeout` and carries the last report.
- A cancelled context returns its error and prints no diagnosis.
- `Diagnose` prints `diagnosis of <target>, what each node sees on its own:`, then per node by name the line `<node>:` and, indented, each `Diagnoser` module's lines in module order. Nodes are asked in parallel, each within 60 seconds.
- When `Machine` is set and no module's `Diagnosis` for a node has `Answered`, it adds from the machine: when `AgentReady`, the outputs of `journalctl -b -u incus-osd -n 20 -o cat` and the same for `incus`, under `incus-osd journal, through the agent:` and `incus journal, through the agent:`. Always the console log's last 40 lines under `console:`.
- `ForEnv`: `Virtual` and `Insecure` true, the environment's name, topology and certificate, and each node's address as `<NodeAddress>:8443`.
- `ForRemote` reads the remote from the client's configuration and nothing else of it. It refuses, naming the remote: one that doesn't exist, with `incus remote list` as the next step. One whose protocol isn't Incus's. One whose address isn't `https://`. One whose `auth_type` is `oidc`, because Virga uses the remote's client certificate, SPEC 7.2. The certificate comes from `conf.GetClientCertificate(remote)` and the server's from the file `conf.ServerCertPath(remote)` when it exists.
- A remote has a list of addresses, and a cluster's remote can list every member. `Entries` is the remote's `LastWorkingAddr` first when it has one, then its `Addrs` in order, none twice. One address that isn't `https://` refuses the remote.

- [ ] **Step 1: Write the failing tests.** The interval is shortened to 20 ms. `XDG_STATE_HOME` is `t.TempDir()`.

```go
// runtime/wait_test.go
func TestWaitHolds(t *testing.T)        // the check reports "a" twice, then holds: nil. Output is "wait w: waiting, a" then "wait w: done".
func TestWaitPrintsChanges(t *testing.T) // reports a, a, b, then holds: the lines are waiting a, waiting b, done
func TestWaitWontRecover(t *testing.T)   // WontRecover(errors.New("StandAlone")) on the first poll: an error with "StandAlone", "failed" printed, no "diagnosis"
func TestWaitTimesOutWithTheDiagnosis(t *testing.T) {
	// deadline 300 ms, a stopped fake as node-1, a module whose Diagnose returns {Lines: ["sees nothing"], Answered: true}.
	// errors.Is(err, ErrTimeout) and the error contains the last report.
	// Output contains "not within 300ms", "diagnosis of", "node-1:", "sees nothing" and "log: " + r.Dir.
}
func TestWaitHonoursCancel(t *testing.T) // cancelled after 50 ms: context.Canceled within 500 ms, no "diagnosis"
func TestDiagnosisFallsBackToTheMachine(t *testing.T) {
	// the module's Diagnosis has Answered false.
	// Machine with AgentReady false and the console "boot line\nlast line": output has "console:" and "last line", and Exec was never called.
	// AgentReady true: output also has "incus-osd journal, through the agent:" and what Exec returned.
	// Answered true: neither ConsoleLog nor Exec was called.
}

// runtime/run_test.go
func TestEventsAsJSON(t *testing.T) // JSON true: every output line of TestWaitHolds' scenario unmarshals into an Event with Kind "wait" and Name "w"
func TestLines(t *testing.T)        // fmt.Fprintln(r.Lines("install"), "node-1: step 1"): output "install: node-1: step 1", as JSON {"kind": "install", "message": ...}
func TestRunLog(t *testing.T) {
	// after an Observe against one fake: Dir is <XDG_STATE_HOME>/virga/runs/<ID>, and Dir/log has a line
	// whose fields, split on spaces, are a time that time.Parse(time.RFC3339, ...) accepts, "GET",
	// "https://" + the fake's address + "/1.0", "200" and a duration.
	// The log contains no response body: the fake's server_version marker "MARKER" isn't in it.
	// A second Run started a second later has a greater ID.
}

// runtime/target_test.go
func TestForRemote(t *testing.T) {
	// a client configuration in t.TempDir() with its own client certificate and these remotes:
	// "home", https://10.0.0.1:8443 with servercerts/home.crt: Entries ["https://10.0.0.1:8443"], the two certificates, Virtual false, Insecure false.
	// "three", the URLs of three fakes that answer as a cluster, the first one stopped: Entries are the three in that order,
	//          and module.Observe on the target reads three members, from the second.
	// "three" with last_working_address set to the third: Entries are [third, first, second].
	// "mixed", https://10.0.0.1:8443 and unix://: refused.
	// "nope", not there:              error contains "nope" and "incus remote list"
	// "sock", unix://:                error contains "sock" and "https"
	// "sso", auth_type oidc:          error contains "sso" and "certificate"
	// "images", protocol simplestreams: error contains "images"
}
func TestForEnv(t *testing.T) // an Env built in Go on 10.171.4.0/24: Addresses["node-1"] == "10.171.4.11:8443", Virtual, Insecure, its certificate
```

- [ ] **Step 2: Run `go test ./runtime/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement the three files.**
- [ ] **Step 4: Run `go test ./runtime/`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `runtime: Add runs, their logs, waits and the diagnosis`.

---

### Task 8: the CLI's skeleton, `status` and `model record`

**Files:**
- Create: `cli/cli.go`, `cli/format.go`, `cli/status.go`, `cli/model.go`, `virga.go`, `cmd/virga/main.go`
- Delete: `doc.go`, its package comment moves to `virga.go`
- Test: `cli/cli_test.go`, `cli/status_test.go` (`package cli_test`)
- Modify: `go.mod`, `go.sum` (`github.com/spf13/cobra`)

**Interfaces:**
- Consumes: Tasks 1 to 7.
- Produces:

```go
package cli

type Config struct {
	Modules  []module.Module
	Topology *topology.Topology
}

// Run runs one command and returns its exit code.
func Run(ctx context.Context, c Config, args []string, stdout, stderr io.Writer) int
```

```go
package virga

type Setup struct {
	Modules  []module.Module
	Topology *topology.Topology
}

func Run(s Setup) // cli.Run with os.Args[1:], a context cancelled by SIGINT and SIGTERM, then os.Exit
```

`cmd/virga/main.go` is `virga.Run(virga.Setup{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference()})`.

Decisions:
- `Run` calls `module.Order` first. A module list that misses a read fails every command with exit code 1 and names the module, SPEC 5.5.
- Persistent flags: `--cluster <remote>`, `--env <name>` with the topology's name as its default, `--format` with `table` as its default.
- `--cluster` and `--env` together are refused. With `--cluster` the command builds its target with `runtime.ForRemote` from `cliconfig.LoadConfig("")` and never connects to the `virga` remote. Without it, `substrate.Connect`, `env.Open` and `runtime.ForEnv`, with `Machine` set to the environment's machines.
- Exit code 2 for: a usage error, `--cluster` with `--env`, an unknown format, a refusal of `ForRemote`, `substrate.ErrNoRemote`, `env.ErrLocked`, `env.ErrSchema`. Every other error is 1. An error prints to stderr as `Error: <text>`, and a command that had a run adds `log: <Dir>/log`.
- `virga status` starts a run, observes once and evaluates every module's `Checks()` in module order.
  - `table`, `compact` and `csv`: one row per node by name through `shared/cmd`'s `RenderTable`. The columns are `NODE`, `ADDRESS`, `MEMBER` (the member's status, or `-`), `ROLES` (comma-joined, or `-`), then each module's `StatusColumns()` in module order.
  - `table` and `compact` then print one line per check, `ok    <name>` or `fail  <name>: <report>`. `csv` prints the rows only.
  - `json` and `yaml` print `{"model": <the model's document>, "checks": [{"name": ..., "holds": ..., "reason": ...}]}`, `reason` left out when the check holds. The YAML is made from the JSON, decoded into `any`, so both have the same keys.
  - It exits 0 whatever the checks say.
- `virga model record <file>` observes once, writes the model's document, indented and ending in a newline, and prints `recorded <n> nodes of <target> to <file>`.
- Every command sets `Short`, `Long` and `Example`, and `Long` ends with its exit codes. `SilenceUsage` and `SilenceErrors` are on, the CLI prints its own errors.

- [ ] **Step 1: Add the dependency.** `go get github.com/spf13/cobra@v1.10.2`, the version Incus already resolves.

- [ ] **Step 2: Write the failing tests.** A helper `lab(t)` starts three fakes that answer as Task 5's `threeMembers` and as Task 4's `installedNode`, writes a client configuration into `t.TempDir()` with the remote `lab` at node-1's URL and a client certificate, and sets `INCUS_CONF` and `XDG_STATE_HOME`. `virga(t, args...)` calls `cli.Run` with both of Virga's modules and returns the exit code, stdout and stderr.

```go
// cli/status_test.go
func TestStatusFormats(t *testing.T) {
	// status --cluster lab, for each format, exit code 0:
	// table:   a line with NODE, ADDRESS, MEMBER, ROLES, RELEASE, NEXT, READY, ROUTE, FALLBACK, ANSWERS, CLUSTERED,
	//          a row with node-1, Online, database-leader, 202612151427 and yes, and below the table
	//          "ok    incusos.ready" and "fail  cluster.healthy: node-3 is Offline: no heartbeat".
	// compact: the same cells and no "+--" border.
	// csv:     encoding/csv reads exactly three records of eleven fields, and no check line.
	// json:    model.core.members has three entries, model.incusos.nodes["node-1"].ready is true,
	//          checks has {"name": "incusos.ready", "holds": true} and cluster.healthy with holds false and a reason.
	// yaml:    decoded, it equals the JSON document decoded.
}
func TestStatusOnlyReads(t *testing.T)   // after status --cluster lab, every request the three fakes saw starts with "GET "
func TestStatusHoldsNoSecret(t *testing.T) // the fakes' "PRIVATE" and "RECOVERY" markers appear in no format's output and not in the run's log

// cli/cli_test.go
func TestNeverTheDefaultRemote(t *testing.T) {
	// the configuration's default remote is a fake named "prod", and there is no remote "virga".
	// status, without flags: exit code 2, stderr has "incus remote add virga unix://", and prod saw no request.
}
func TestClusterAndEnvExclude(t *testing.T) // status --cluster lab --env x: exit code 2, stderr names both flags
func TestUnknownRemote(t *testing.T)        // status --cluster nope: exit code 2, stderr contains "nope"
func TestBadFormat(t *testing.T)            // status --cluster lab --format xml: exit code 2, stderr lists csv, json, table, yaml, compact
func TestUsageError(t *testing.T)           // status --no-such-flag: exit code 2
func TestFailurePrintsTheLog(t *testing.T)  // lab's three fakes stopped: status --cluster lab is exit code 1 and stderr has "log: " under XDG_STATE_HOME
func TestModelRecord(t *testing.T) {
	// model record <file> --cluster lab: exit code 0, stdout "recorded 3 nodes of lab to <file>".
	// model.Load(file, module.Codec(both modules)) has three members and both parts.
}
func TestMissingModule(t *testing.T)   // a Config whose only module reads "cluster": exit code 1, stderr contains "cluster", before any request
func TestHelpIsComplete(t *testing.T)  // every command of the tree has Short, Long and Example, and its Long contains "Exit codes"
```

`TestHelpIsComplete` needs the tree: `cli` exports nothing more for it, the test calls `virga(t, <path>..., "--help")` for each of `status`, `model`, `model record`, and Task 9 extends the list.

- [ ] **Step 3: Run `go test ./cli/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 4: Implement `cli`, `virga.go` and `cmd/virga/main.go`.**
- [ ] **Step 5: Run `go test ./cli/ ./...`, `go build ./cmd/virga`, then `just fmt && just check`.** Expected: PASS, a binary, exit 0. Delete the built binary.
- [ ] **Step 6: Commit** `go.mod: Add cobra`, `cli: Add the command tree with status and model record`, `virga: Add Setup and Run`, then `cmd/virga: Add the binary`.

---

### Task 9: `virga env` and `virga release`

**Files:**
- Create: `cli/env.go`, `cli/release.go`
- Modify: `release/store.go`, `cli/format.go`
- Test: `release/store_test.go`, `cli/release_test.go`, `cli/cli_test.go` (the help list)

**Interfaces:**
- Consumes: Tasks 6 to 8, `install.Nodes`, `release.Store`.
- Produces:

```go
package release

type Stored struct {
	Version  string
	Channels []string // from the stored index
	ISO      bool     // the decompressed install ISO is in the store
	Bytes    int64    // the directory's size
}

func (s *Store) List() ([]Stored, error)     // newest first
func (s *Store) Delete(version string) error // removes the release's directory
```

Commands:

| Command | What it does |
|---|---|
| `virga env create [name] [--pool <pool>] [--secureboot] [--release <version>]` | resolves the release, `env.Create` with the lock, `install.Nodes`, unlocks |
| `virga env delete <name>` | `env.Delete` |
| `virga env list [-c <columns>]` | `env.List` as a table |
| `virga env show [name]` | one environment as a document |
| `virga env unlock <name>` | `env.ForceUnlock` |
| `virga release list [-c <columns>]` | `Store.List` as a table |
| `virga release fetch [version]` | `Resolve`, `Ensure` and `ISO`, the newest stable without an argument |
| `virga release delete <version>` | `Store.Delete` |

Decisions:
- `name` defaults to the topology's name where it is optional. The environment's name is the argument, not `--env`, which `env` commands refuse.
- `env create` resolves `--release`, else the topology's release, else the newest stable, with `Store.Resolve`. Its command for the lock is `virga env create`. It starts a run, and `install.Options.Log` is the run's `Lines("install")`, so the install's lines are events. It ends with `environment <name> is installed at <release>`.
- When the install fails, the environment stays as the failure left it, unlocked, and the error names `virga env delete <name>`.
- `env delete` of an environment that doesn't exist is exit code 0 with `environment <name> doesn't exist`.
- `env unlock` prints whose lock it removed, or that there was none.
- `env create`, `delete` and `unlock` print lines, or JSON events with `--format json`. They accept any other format as lines.
- `env list` columns, by letter: `n` NAME, `r` RELEASE, `N` NODES, `s` SUBNET, `l` LOCK, which is `<command> (pid <pid> on <host>)` or `-`. `release list`: `v` VERSION, `c` CHANNELS, `i` ISO, `s` SIZE. `-c` takes letters in the order to print, all of them by default, and an unknown letter is a usage error. `json` and `yaml` print the whole records whatever `-c` says.
- `env show` prints `name`, `id`, `schema`, `release`, `subnet`, `pool`, `secureboot`, `lock`, `nodes` (each with `name`, `address` and `mac`) and `topology`. Its format is `yaml`, the default for this one command, or `json`. Any other is refused. It never prints the client key. The certificate is public and isn't printed either, to keep the document short.
- The store is `release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}`. `fetch` gets what creating an environment needs first, the index and the install ISO. The other files come through the mirror when a node asks, as in phase 1.
- `Store.Delete` validates the version as the store's other methods do and removes nothing outside `Dir`. A version that isn't in the store is an error.
- The `env` commands need the host, so Task 10's system test is what covers them.

- [ ] **Step 1: Write the failing tests.**

```go
// release/store_test.go
func TestList(t *testing.T) {
	// a store with 200 (index listing it on stable, a decompressed ISO) and 100 (its index only):
	// [{Version "200", Channels ["testing", "stable"], ISO true, Bytes > 0}, {Version "100", ISO false}].
	// An empty or missing Dir: an empty list, no error.
}
func TestDelete(t *testing.T) {
	// Delete("200") removes Dir/200 and leaves Dir/100.
	// Delete("999"), Delete("") and Delete("../100") are errors, and Dir/100 is still there.
}

// cli/release_test.go, XDG_CACHE_HOME is t.TempDir() holding the two releases above
func TestReleaseList(t *testing.T)   // table has VERSION and both rows, 200 first. -c v --format csv is "200\n100\n". -c x is exit code 2.
func TestReleaseDelete(t *testing.T) // release delete 100: exit code 0, the directory is gone. release delete 999: exit code 1, stderr names 999.
func TestEnvRefusesEnvFlag(t *testing.T) // env list --env x: exit code 2
```

Extend `TestHelpIsComplete` with `env`, `env create`, `env delete`, `env list`, `env show`, `env unlock`, `release`, `release list`, `release fetch`, `release delete`.

- [ ] **Step 2: Run `go test ./release/ ./cli/`.** Expected: FAIL, doesn't compile.
- [ ] **Step 3: Implement** the store's two methods, the column helper in `cli/format.go`, `cli/release.go` and `cli/env.go`.
- [ ] **Step 4: Run `go test ./...`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 5: Commit** `release: List and delete stored releases`, then `cli: Add the env and release commands`.

---

### Task 10: the proof on a virtual node, and recorded models

**Files:**
- Create: `test/system/cli_test.go`, `test/models/installed.json`, `test/models/paused.json`, `test/models/fallback.json`, `incusos/recorded_test.go`, `cluster/recorded_test.go`

**Interfaces:**
- Consumes: everything above. `oneNodeTopology`, `name`, `settings`, `raw` and `requireGone` are phase 1's helpers in `test/system/`.

One test function, so the node installs once. Its subtests run in order and share the environment. `virga(t, args...)` calls `cli.Run` with `cli.Config{Modules: both, Topology: oneNodeTopology(n)}`, so the topology's name, and with it `--env`'s default, is the test's own environment. `record(t, file)` runs `model record` into `$VIRGA_RECORD/<file>` when that variable names a directory, and into `t.TempDir()` otherwise.

- [ ] **Step 1: Write `TestCLI`** in `test/system/cli_test.go`:

```go
func TestCLI(t *testing.T) {
	// "create":  env create <n>, with --pool and --secureboot from settings(t): exit code 0.
	//            stdout contains "install: node-1: step 8, installed" and "is installed at".
	//            The project's profile virga-lock is gone afterwards.
	// "list":    env list --format csv has a record that starts with <n> and holds the release.
	//            env show <n>: yaml with the subnet and node-1's address, and without "PRIVATE KEY".
	//            release list has the release with ISO yes.
	// "status":  status in table, compact, csv, json and yaml, exit code 0 each.
	//            table: a row with node-1, the release, yes, direct and :8445. "ok    incusos.ready",
	//            "ok    incusos.diagnosable", "ok    incusos.trusted" and "fail  cluster.healthy: no cluster is formed".
	//            json: model.incusos.nodes["node-1"] has ready true, route "direct", uptime > 0, the application incus at the release,
	//            a drive with boot true, and fallback {address ":8445", active false}. model.incusos.virtual is true.
	//            model.cluster.nodes["node-1"] is {answers true, clustered false}. The output has no "PRIVATE KEY".
	// "record":  record(t, "installed.json").
	// "paused":  freeze node-1 through the raw client. A runtime.Run on the environment, with Machine set,
	//            waits for incusos.Ready with a deadline of 30 s: errors.Is(err, runtime.ErrTimeout).
	//            Its output contains "node-1 doesn't answer", "diagnosis of", "console:" followed by at least one line,
	//            and no "journal". record(t, "paused.json"). Unfreeze, then install.Ready succeeds.
	// "fallback": with an incusos.Client on node-1: read /1.0/system/fallback-listener, PUT its config back with persistent true,
	//            poll until state.active. POST /1.0/applications/incus/:stop.
	//            Wait 30 s for a check that node-1's Route is RouteDirect: ErrTimeout.
	//            Its output contains "answers on its IncusOS API by the fallback route", "incus-osd journal:" followed by
	//            at least one line, and no "console:". record(t, "fallback.json").
	// "delete":  env delete <n>: exit code 0, and requireGone.
}
```

- [ ] **Step 2: Run `just system -run TestCLI`.** Expected: PASS in about six minutes. Read a failure against these before changing code:
  - `paused` prints no console lines: Incus may not read a frozen machine's console. Stop and report it with the output. The spec's first diagnosis proof rests on it.
  - `fallback`'s `PUT` is refused: it needs the trusted certificates sent back with it, SPEC 5.4 step 8.
  - `fallback` shows the direct route still answering: `:stop` returns before Incus is down, poll until port 8443 refuses.
  - A journal section is empty: the unit names are `incus-osd` and `incus`, check them with `journalctl --list-units` through the agent and report what differs.

- [ ] **Step 3: Run `just system`,** every system test. Expected: PASS.

- [ ] **Step 4: Record the models.** `VIRGA_RECORD=$PWD/test/models just system -run TestCLI`. Read the three files and confirm none holds a key, a token or a recovery key.

- [ ] **Step 5: Write the tests against the recordings.** Both load with `model.Load("../test/models/<file>", module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))`.

```go
// incusos/recorded_test.go
func TestChecksOnRecordedModels(t *testing.T) {
	// installed.json: Ready, NodeReady("node-1"), Diagnosable and Trusted hold.
	// paused.json:    Ready fails and its text contains "node-1 doesn't answer". Diagnosable and Trusted fail.
	// fallback.json:  Ready and Trusted hold. node-1's Route is RouteFallback, its Fallback is Active and Persistent.
}

// cluster/recorded_test.go
func TestChecksOnRecordedModels(t *testing.T) {
	// installed.json: Healthy fails with "no cluster is formed". node-1 answers and isn't clustered.
	// paused.json:    node-1's Answers is false.
	// fallback.json:  node-1's Answers is false, Incus is stopped.
	// all three:      MemberIs("node-1", Online) fails with "isn't a member".
}
```

- [ ] **Step 6: Run `just test`, then `just fmt && just check`.** Expected: PASS, exit 0.
- [ ] **Step 7: Commit** `tests: Add the system test for the CLI and the diagnosis`, `tests: Record models of a virtual node`, `incusos: Test the checks against recorded models`, then `cluster: Test the checks against recorded models`.

---

### Task 11: the real cluster, and the record of the phase

**Files:**
- Modify: `docs/SPEC.md` (sections 5.6, 6.2, 9, 10.1, 10.2, 11, 11.1, 14)

- [ ] **Step 1: Ask the user to read their real cluster.** An executor doesn't run these. The user picks the remote.

```
go run ./cmd/virga status --cluster <remote>
go run ./cmd/virga status --cluster <remote> --format json > /dev/null && echo ok
grep -c ' https://' ~/.local/state/virga/runs/<the run's id>/log
grep ' https://' ~/.local/state/virga/runs/<the run's id>/log | grep -vc '^[^ ]* GET '
```

Expected: a row per member with its release and `yes` under READY, the second command prints `ok`, the third a number above zero, and the fourth `0`, every request was a `GET`. The fourth relies on each log line starting with its time as one token, Task 7. Ask the user for the table with anything they want left out, and for what looked wrong.

`fail  incusos.diagnosable` with `random port` is expected on this cluster: its seeds set no `listen_address`. Report it in section 11.1 as what the check found, and don't stop on it. A member shown as `no answer`, or any other check that fails on a healthy cluster, is a finding: stop and report it before writing section 11.

- [ ] **Step 2: Record the decisions** in `docs/SPEC.md`, each where its subject is:
  - 5.5: `model.Secret`'s rule, Incus's hidden keys and the word rule.
  - 5.6 "Waits": the remedy is a step, and section 14 moves it to phase 3's "Delivers".
  - 6.2 "Reaching a node's IncusOS API": a virtual node's server certificate isn't verified and why, a real cluster's is pinned to the remote's stored certificate as the Incus client pins it. A remote's addresses are tried in order. A change goes on the route that last answered and is never sent twice. A real node's fallback listener becomes a route once an earlier observation says where it listens.
  - 9: `virga status` exits 0 when it could observe. `virga env show` prints YAML by default.
  - 10.1: the setup lists `incusos.Module{}` and `cluster.Module{}`.
  - 14, phase 2: `virga env` is `create`, `delete`, `list`, `show` and `unlock`. Phase 3 gains the wait's remedy, `virga <module> <check>` and what a module keeps.

- [ ] **Step 3: Update the status.** Section 10.2 gets a sentence on what phase 2's system tests cost, from Task 10's run. Section 11's first line names phase 2. Its `status` row gets the date under "Decide tests" for the checks against recorded models, "yes" with the date and release under "Virtual cluster", and "yes" with the date under "Real hardware" once Step 1 passed. Section 11.1 gets its first entry: `virga status --cluster`, the date, the Incus and IncusOS versions the user's table showed, and that the run's log held only `GET` requests. Section 11.2 becomes "Everything else".

- [ ] **Step 4: Run `just check`.** Expected: exit 0.
- [ ] **Step 5: Commit** `docs: Record what phase 2 settled`.

---

## Proof

Phase 2 is done when `just check`, `just test` and `just system` pass on the workstation, the user's read of a real cluster passed, and section 14's four proofs map to these:

| Proof in SPEC 14 | Where |
|---|---|
| `virga status` on a virtual node, in every format | `TestCLI`, "status" |
| a timed-out wait prints the diagnosis, with the machine paused, the console log is all that's left | `TestCLI`, "paused" |
| the same with Incus stopped and the fallback listener active, the journals come over the listener | `TestCLI`, "fallback" |
| `virga status --cluster <remote>` on the real cluster, reading and changing nothing | Task 11 Step 1, and `TestStatusOnlyReads` |
| checks unit-tested against recorded models | `TestChecksOnRecordedModels` in `incusos` and `cluster` |
