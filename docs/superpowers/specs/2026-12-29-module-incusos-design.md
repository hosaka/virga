# incusos

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12a](2026-12-29-phase-12-a-running-cluster-design.md#phase-12a-a-pool-differs-from-node-to-node) and [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed).

The incusos module owns what happens to a node's operating system: updates, reboots, the nodes' storage and install media.

## Its part of the model

Per node, a member or not, read from that node's own IncusOS API:

| What | From |
|---|---|
| the running release, the release staged for the next boot, whether the system is ready, the uptime, and when the node booted, below | `GET /1.0`, `environment.os_version`, `os_version_next`, `system_is_ready`, `uptime`, and the read's round trip |
| the boot's id, empty when the journal can't be read | `GET /1.0/debug/log?boot=0&entries=1`, `_BOOT_ID` |
| whether IncusOS reboots by itself once it has staged an update, the update channel, check frequency, and the last check: its status, when it began, whether a reboot is needed, and on a node that reports them whether a check runs and the OS's own status | `GET /1.0/system/update`, `auto_reboot`, `channel`, `check_frequency`, `status`, `last_check`, `needs_reboot`, `in_progress`, `os_status` |
| the provider | `GET /1.0/system/provider` |
| each application's version, its friendly version and whether it's pinned, or why its read failed | `GET /1.0/applications/<name>` |
| each drive: its id, whether it boots the node and the pool it's a member of. Each pool: its type, drives and volumes. | `GET /1.0/system/storage` |
| the security state: Secure Boot, the TPM, whether the node counts itself degraded. Never the recovery keys. | `GET /1.0/system/security` |
| the fallback listener: whether it's active, its address, whether it's persistent, and the fingerprints of the certificates it trusts | `GET /1.0/system/fallback-listener` |
| the route that answered, below | the client |
| the reason, when the node doesn't answer | the failed request |

The boot is the answer's time less the uptime, to the second, `booted`, the latest the node may have booted. `boot_spread` is how much earlier it may have booted, in whole seconds: the read's round trip, rounded up to the second, and the second the uptime is truncated to. `virga incusos reboot` tells a reboot by the boot's id, and by these times where a model has no id, below. The uptime alone can't tell it, since it passes the value it had before again minutes after the reboot.

The update state is read before `GET /1.0`, so a check that ends between the two is never read as over with its release not staged yet. The journal is read last, so one that never answers takes no other read's time.

In an update's run, and in the statuses of incusos and linstor, the part also holds `offers`, what each `images` provider the nodes follow offers: for each `server_url` and channel, the newest release that carries the channel, none when no release does, or why the index couldn't be read. A node that isn't a member of a formed real cluster is left out, [Real clusters](2026-12-29-real-clusters-design.md). The update and the two statuses read `<server_url>/index.sjson` once per server, the update when its run starts, [Operations](2026-12-29-operations-design.md), and a status before it prints. Each read gets 30 seconds and presents no certificate. A virtual cluster's is read with no proxy, since the mirror is on the host's bridge. A real cluster's is read through the workstation's proxy settings and verified, [Releases](2026-12-29-incusos-releases-design.md). An offer also has the version of the LINSTOR satellite that the release carries, or why that wasn't read. It is read only where a member the offer is for has the application `incus-linstor`, from the release's `image-manifest` of that component for the node's architecture, a file of the index that is checked against its `sha256` as any other. A manifest that can't be read refuses nothing, the plan then says that the version isn't known, [linstor](2026-12-29-module-linstor-design.md). No observation reads an index: `virga status` and a power-on's waits must not depend on upstream, and after a power cut there may be no internet yet.

An application whose read fails keeps the reason and leaves the rest of the node read. With Incus stopped, incus-osd answers 500 for the `incus` application, and that is the node the fallback route exists to read.

The part also holds what the module kept, the pools Virga created, below.

## Reaching a node's IncusOS API

Checked against `incus-osd` at `f64ffc4` and Incus at `42684fb`. incus-osd has no network listener of its own.

- Incus serves the IncusOS API under `/os` on its port 8443.
- The fallback listener serves it when Incus can't. incus-osd starts the listener by itself when Incus fails to start, when the node's local storage fails to come up, and when the node boots from its backup image. With `persistent` set, it starts at every boot. In an update from Incus 7.7 to 7.8, a member whose Incus waited for the others for under 30 seconds didn't start it, [Phase 6: update](2026-12-22-phase-6-update-design.md).
- The listener is on a random port unless `listen_address` fixes one.
- It trusts only the client certificates in its own configuration. incus-osd fills that list once, when Incus is first set up, with the client certificates in the preseed of the node's Incus seed. A certificate added to Incus later isn't on it.
- An Incus that is still starting answers a remote client with 503, `/os` included. A member that was updated ahead of the others stays in that state until they catch up, and the startup check admits requests that another member forwards, both read from the code. On the update from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind caught up within 28 seconds, below, and the member ahead was read at its own address throughout, though one read of it stalled for 23 seconds before it answered. While its Incus restarted, the other members answered 500 for it, `Missing event connection with target cluster member` and `Target cluster member is unavailable`, and the next poll read it at its own address again. A request forwarded to a member that waits longer hasn't been seen to work, [Phase 6: update](2026-12-22-phase-6-update-design.md) and [Assumptions about upstream](../../UPSTREAM.md).
- An Incus whose database has lost its quorum still serves `/os`. The last member of a power-off, the others off, answers its `:poweroff` on its own address, [cluster](2026-12-29-module-cluster-design.md), seen on Incus 7.7 and 7.8. An Incus that is shutting down serves it too: the 503 it answers then leaves the `os` API out, `cmd/incusd/daemon.go` at 7.7.0 and 7.8.0.
- IncusOS refuses to stop Incus, `:stop`, unless the fallback listener is active.

The module's client tries these routes to a node, in order:

| Route | When it works |
|---|---|
| the node's own address, port 8443, `/os` | Incus on the node is up. The normal case, and the only route to a node that isn't a member. |
| another member that is `Online` or `Blocked`, with `?target=`, by name | the node is a member, and this machine can't reach it at its own address or its Incus is starting. While a stage runs every member behind is `Blocked`, so those are tried too. |
| the node's fallback listener | it is active, and Virga knows where it listens: on a virtual node the port the install fixed, on a real one the port found in an earlier model, else in the model at hand, else a port the other nodes report for theirs, below |
| another member that is `Evacuated`, `Evacuating` or `Restoring`, with `?target=`, by name | the node is a member. Incus passes the request on whatever the state of the member that got it, `apiOSProxy` in `cmd/incusd/api_os.go`, read at 7.8.0, so such a member serves, and it can be the only one this machine reaches. These come after the fallback listener because Incus never says `Offline` of a member that was evacuated before it went down, so one of them can be off, or take a request and never answer, and ahead of the listener it would hold it up for its share of the time, below. The gate `<member> is lost` of `virga cluster remove` relies on that read, [cluster](2026-12-29-module-cluster-design.md). |

- **A route didn't answer** when the request failed before a response, or the response was 502 or 503. An Incus that is starting answers 503, and Incus's proxy answers 502 when incus-osd is down.
- **On a route through another member a 500 is no answer either.** Incus answers 500 when the forwarding member can't reach the target, read in Incus at `b2f925d`.
- **Any other status is the node's own answer,** an error included, and no other route is tried. While a route before it is still asked, an error waits for that one to end, since a listener that doesn't trust the client refuses what a slow member may still give.
- **A client tries the route that answered last first,** then the others in order. Every observation starts a fresh client, so each one reaches a node at its own address first, [Real clusters](2026-12-29-real-clusters-design.md).
- **A member that hangs holds the next route up for its share of the time.** An observation's read of a node has 30 seconds over all its routes. A request through another member has the time left divided by the routes left, itself among them, and then the next route is asked beside it. The request goes on, so a slow member is still heard, and the first route that answers ends the others. The node's own address and its listener have all the time left before the next route is asked, so one that takes the request and never answers uses it up. A module that reads the node later in the same observation passes over what was silent before, [The model and checks](2026-12-29-model-and-checks-design.md), but not over a member that hung until another route answered, whose request was cancelled. It gives that one its share of the time again.
- **A change goes by the route that answered last and no other.** A request that failed without an answer may still have been carried out, so a change is never sent twice. The client marks the error of a change that went out and lost its answer, so a step can tell it from one that never left, as a power-off's does, [cluster](2026-12-29-module-cluster-design.md).
- **A virtual node's server certificate isn't verified.** It doesn't exist before the first boot and changes when the node joins a cluster, and the test LAN is a bridge on the host.
- **A real cluster's certificate is pinned** to the one the Incus client stored for the remote, as the client itself does it, so a member reached at its own address verifies without a hostname. A remote with no stored certificate is verified by the system's roots.
- **A virtual node gets `listen_address: ":8445"` at install** and nothing else. A failed Incus is then reachable at a known port, and the listener still starts only when incus-osd starts it, as on a real node with defaults.
- **A virtual node's listener trusts Virga** because the environment's client certificate is in every node's Incus seed, [Installing IncusOS](2026-12-29-installing-incusos-design.md).
- **A real node's listener is found in an earlier model:** the run's last whole observation, or for a resume's first observation the recorded model. An observation that leaves the node unread keeps the listener's address the earlier model had, so the route outlasts it when no other node reports the same port. The update's waits on a real cluster are where that matters. A module that reads the node after this one in the same observation takes the port this one just found.
- **The other nodes' ports are tried next.** A run's first observation has no earlier model, so it would have no fallback route to a node whose Incus is already down, the very node a removal must not take for lost. Once every node is read, each real node that no route answered and whose port was unknown is tried at its host on each port the nodes read report for their listeners, by that route alone, in port order. What a node that isn't a member of a formed cluster reports isn't tried on another, [Real clusters](2026-12-29-real-clusters-design.md). The first that answers reads the node, by the route `fallback`. A listener on a random port has no `listen_address` and reports no port, so on a cluster where no node reports one, a node whose Incus died and whose address no earlier model has can't be tried this way, and `virga cluster remove` notes it, [cluster](2026-12-29-module-cluster-design.md).
- **A real cluster's fallback listener is read and never changed.** `virga status` reports two things per member: whether the listener has a fixed port, and whether it trusts the certificate Virga is using. Without both, that member can't be diagnosed through the API once its Incus fails.

## The nodes' storage

Bootstrap, join and `virga linstor setup` give each node its storage through this module's gates and steps, [cluster](2026-12-29-module-cluster-design.md) and [linstor](2026-12-29-module-linstor-design.md). On a node, a pool of the cluster module's settings is an IncusOS pool on the drives the pool names, with a volume `incus` in it for Incus. On a node that the pool's `in_local` lists, it is a volume with the pool's name in `local`, the pool that IncusOS itself has on every node. linstor's is the pool that its section's `os_pool` names, `linstor` by default, on the drives of the section, with a volume `linstor` for LINSTOR. A drive is found by its id under `/dev/disk/by-id/`: on real hardware the id the topology gives it, on a virtual node its device's, [The substrate](2026-12-29-substrate-design.md).

The gates are the drive rule of [cluster](2026-12-29-module-cluster-design.md), one per drive of each pool, and its note for a drive that looks free on a node where the module kept a pool on it. A pool that the node has already, `local`, has no drives to judge. Its gate is `pool <node>:<pool>`, which refuses when the node wasn't read and when the node lacks the pool, `node-2 has no pool local`. The plan has that gate once for a node, however many volumes go into the pool. The steps, pool by pool:

| Step | `Do` | `Done` |
|---|---|---|
| `wipe <node>:<drive>`, only for a drive `--wipe` names that the model shows free | reads `GET /1.0/system/storage`. A drive that is in the pool being created already is left as it is, with a line saying so. For any other it sends `POST /1.0/system/storage/:wipe-drive`, and the node's answer is the step's. The request gets 5 minutes, since IncusOS wipes while it runs and stops when it ends. | none |
| `create pool <pool> on <node>`, only for a pool on drives | reads `GET /1.0/system/storage` and sends its `config` back by `PUT` with `pools` set to this pool alone: its name, its type and its drives' ids. Every other field goes back as the node gave it, one Virga doesn't know included. Then it prints the reminder to save the pool's key, [cluster](2026-12-29-module-cluster-design.md), and keeps the pool's drives. | the node has the pool |
| `create volume <pool>/<volume> on <node>` | `POST /1.0/system/storage/:create-volume`, the volume `incus` for the use `incus`, or `linstor` for the use `linstor`. On a node that the `in_local` of a cluster module's pool lists, it is a volume in `local` with that pool's name, for the use `incus` and with the `local_quota` as its `quota`. That step is `create volume local/data on node-2` for one. | the pool has the volume |

- **The wipe reads the node first.** A resume plans from the recorded model, where the drive was still free, and may add `--wipe` for a drive that an earlier run already put in its pool. IncusOS refuses to wipe a drive in a pool, so without the read that operation could only be abandoned.
- **A quota is sent in bytes and printed as a size,** in the largest unit from B to EiB that divides it with nothing left over. For a `local_quota` of `2GiB` the step says `with a quota of 2GiB`, and for `20GB` it says `with a quota of 19531250KiB`. For a volume without a quota it says nothing about one. IncusOS sets a quota only when it creates a volume, [Assumptions about upstream](../../UPSTREAM.md), and the step is done once the volume is there, so another `local_quota` changes nothing on a volume that exists.
- **What the module keeps** is the pools Virga created, by node, drive and pool. A pool step writes its node's drives into what the run's newest observation shows kept, in place of what was kept for them before, so the pools a bootstrap creates on every node add up.
- **A pool the node refuses to create** fails its step at once with the node's answer, and says a drive may hold a pool from before a reinstall, with the drive rule's two ways out: import it with its key, or resume with `--wipe` for each of the pool's drives. No error text of IncusOS is parsed to tell an old pool from another cause.
- **An error status the node answered is marked final,** [Operations](2026-12-29-operations-design.md), so the module's steps fail at once on it. A request that got no answer is left to `Done`.

## The status

`virga incusos status` shows the release of every node, what each images server offers and the release that the coming update brings, [The module interface](2026-12-29-module-interface-design.md). The columns are the five that the module has in `virga status`, with the same values: `RELEASE`, `NEXT`, `READY`, `ROUTE` and `FALLBACK`.

Its `Observe` is `incusos.ObserveOffers`, the read of the offers that the update makes, above.

- **The mirror of a virtual cluster runs only during an install and while a test offers a release.** On an environment outside a test, the `images server` line of `virga incusos status` therefore says that the server wasn't read. While every member has staged one release that one of them doesn't run yet, `next update` in both statuses still goes by that release. Otherwise, when a member was read and the members follow one images server and channel, it says in both that the images server wasn't read.
- **A server that gives no answer doesn't fail the status,** which says why and exits with 0.

The lines under the table:

- **`offer`** is there once for each channel that the nodes follow: `202612300210 on the channel stable`. A channel without a release gives `no release on the channel stable`. A server whose index wasn't read has no `offer` line.
- **`next update`** is always there, with one of the texts below. `incusos.NextUpdate` gives the release and this text, and names the same release as `incusos.Target`, which the update's plan uses. The one exception is an offered release that every member runs already: `Target` returns it, and `NextUpdate` returns none, with a text that starts with `none`.
- **`images server`** is the last line, and the one place that shows the URL: `https://images.example.org`. If the index of the server wasn't read, the line has the reason after the URL, `https://images.example.org, not read: <reason>`. The status has the line only when a node's provider is `images`, since Virga reads the offers of no other provider.

| Case | Text of `next update` |
|---|---|
| The provider offers a newer release than the members run | `brings IncusOS 202612300210` |
| Every member staged the release already | `brings IncusOS 202612300210, which every member staged` |
| Every member runs the offered release | `none, every member runs IncusOS 202612300210, the newest that the images server offers` |
| The server has no release on the channel | `none, the images server has no release on the channel stable` |
| A member runs a newer release than the offered one | `none, node-2 runs 202612300210, newer than the offered 202612240411` |
| The index wasn't read | `not known, the images server wasn't read`. The last line has the reason. |
| The members don't follow one provider and channel | `not known, ` and how they differ, such as `node-3 follows the channel testing and the other members follow stable` |
| Virga didn't read what the images server offers on the members' channel | `not known, Virga didn't read what the images server offers on the channel stable` |
| No cluster is formed | `not known, no cluster is formed` |
| No member was read, the provider isn't `images`, or the members name no channel | `not known, <reason>`, with `Target`'s reason and without its advice on how to go on |

Nodes that name more than one images server get a last line for each server. Each `offer` line then ends with its server, `202612300210 on the channel stable of https://images.example.org`, because nothing else tells the offers apart.

## `virga incusos media <node>`

Builds the install image for a real node. It is a local command, [The module interface](2026-12-29-module-interface-design.md): it reaches no cluster and has no plan. Whoever boots the stick installs IncusOS on the disk the node's `install` seed picks.

| | |
|---|---|
| Input | the node's entry in the topology with its `hardware` seeds, [The topology](2026-12-29-topology-design.md) |
| `--release` | the release to install, the newest on `stable` without it |
| `--architecture` | `x86_64` or `aarch64`, this machine's without it |
| `--output` | the image's path, `<node>-<release>.img` in the working directory without it |
| `--remote` | the Incus remote of the cluster the node is for, for the node to trust the certificate the client presents to it |
| Output | one raw image file for a USB stick, the release's raw image with the node's seeds in its seed partition, [Installing IncusOS](2026-12-29-installing-incusos-design.md). Then a line, `wrote <path>: IncusOS <release> for <node>. Write the whole file to a USB stick`. |
| Certificate | The certificate the Incus client presents goes into the Incus seed's preseed as a trusted client. Bootstrap and join reach the node with it, and the node's fallback listener trusts it from the first boot. It is `client.crt`. With `--remote` it is the remote's own, `clientcerts/<remote>.crt`, when the client has that one and its key, else `client.crt`. No key goes into an image. |

The seeds are the node's `hardware`, completed:

| Seed | What the image gets |
|---|---|
| `install` | `hardware.install` as it is |
| `network` | `hardware.network`, or an empty one, which IncusOS configures by itself. Where they aren't set, its hostname is the node's name and its domain and timezone the topology's. |
| `incus` | no defaults, and the client certificate trusted as `virga` |
| `applications` | `incus`, then those of `hardware.applications`, then what the modules add, [Installing IncusOS](2026-12-29-installing-incusos-design.md), each once |
| `update`, `provider`, `services` | `hardware`'s, and no such seed without one, which leaves IncusOS its defaults. The pin of [Releases](2026-12-29-incusos-releases-design.md) is for virtual clusters only. |

- **It refuses, with exit code 2,** a node the topology lacks, a node with no `hardware.install`, since an image without an install seed runs from the stick and installs nothing, a `hardware.update` that IncusOS wouldn't take, an Incus client without a `client.crt` and its `client.key`, naming `incus remote generate-certificate`, a `--remote` the client doesn't have, and an output that exists.
- **An image has one primary application, Incus,** since IncusOS refuses a second. Applications that name `incus-lts-7.0`, `migration-manager` or `operations-center` are refused before the release is looked up, with exit code 2: `node node-1: hardware.applications has operations-center, which can't be installed beside Incus. IncusOS takes one primary application, and that is Incus`.
- **The release's index has to be signed by upstream,** [Releases](2026-12-29-incusos-releases-design.md). It is verified on every run, a stored index too, before the raw image is fetched. One that isn't fails the command with exit code 1.
- **Only you can read the image,** mode 0600, since the seeds may hold a key or a password. A failure or an interrupt leaves no image.
- **The raw image stays in the release store,** [Releases](2026-12-29-incusos-releases-design.md), so a second node's image needs no download.

## What IncusOS does on an update

Checked against `incus-osd` at `f64ffc4` and its documentation.

- `POST /1.0/system/update/:check` returns at once and the check runs behind it. It updates Secure Boot keys, then every application, then the OS.
- An application update is applied at once. Incus restarts. `incus-linstor` has no reload of its own, so its new satellite is on disk and starts at the next boot.
- The OS update is downloaded and staged. It takes effect at the next boot, and `os_version_next` names it.
- A pinned application, `pin_current_versions`, is skipped by the check.
- `POST /1.0/applications/<name>/:check-update` checks one application.
- A check's last status is `OS update check completed` when it staged nothing and `<os> has been updated to version <version>` when it staged a release, `internal/update/update.go`. Any other status it ends on is a failure, most of them starting with `Failed to`.
- Some statuses are those of a check that goes on: `Checking for Secure Boot updates`, `Secure Boot update check completed`, `Checking for application updates`, `Application update check completed` and `Checking for OS updates`. So are the failures of an application, which the check goes past to the OS: `Failed to check for update for application '<name>'`, `Failed to reload application`, `Failed to load application` and `Failed to start application`. `Skipping update check outside of maintenance window(s)` is written over a running check's status by the scheduler, and `last_check` stays as it is.
- From `cf98c0cf` on, incus-osd reports whether a check runs, `in_progress`, and the last status of the OS and of each application apart, `os_status` and `application_status`. Daily releases from 202612202004 on have them, and no stable release yet.
- From `9b828801` on, an application tied to the running release that isn't offered for it, `gpu-support` for one, ends the check before the OS, `ErrRebootRequired`. Its status is that of a check that goes on, `Failed to check for update for application 'gpu-support'`, and `in_progress` tells the two apart.
- IncusOS never installs an OS release older than the running one. It does stage one that is older than a release it staged before.
- With `auto_reboot` set, incus-osd reboots the node as soon as a check has staged an OS update, with no evacuation.
- While members run different Incus versions, Incus reports the ones behind as `Blocked` with "Needs updating to newer version".
- On the update from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind were `Blocked` for 1 to 28 seconds once the first member's Incus ran 7.8. Then every member began a check within the same 0.3 seconds, the first one again too, and the members behind staged the target on their own, before the update reached them. What started those checks wasn't verified.

## `virga incusos update`

Brings every member to the release its provider offers, in two phases, the way Operations Center rolls a cluster.

The target comes from the model, in this order:

1. **The release every member read has staged,** when at least one of them doesn't run it yet. A second `virga incusos update` rolls what the first staged this way.
2. **Else what the members' provider offers on their channel,** the part's offer for their `server_url` and channel, read when the run starts.
3. **Else the target is unknown:** with a provider other than `images`, with members that name no channel, since IncusOS then takes a release of any, and with an index that couldn't be read or verified. The update is then refused, with the hint that `--stage-only` stages what the provider offers and a second run rolls it. `--stage-only` checks every member and waits for each check to finish.

Two offers refuse the update, with `--stage-only` too: none, when no release carries the channel, and a release older than what a member runs, since IncusOS installs no older one. Where every member runs and has staged the target already, and no hook needs one rebooted, a note says so, `every member runs <release>, the newest on <channel>, nothing to update`, the plan has no step and the operation ends done. Where a hook can't tell whether one has to reboot, a gate below refuses the update unless it knows within 10 seconds that none has to, since exit code 0 would say that the cluster is updated. The note then ends at the channel, since an update that a command or a person carries out prints it with no gate judged.

An `images` provider with no `server_url` follows upstream's server, `https://images.linuxcontainers.org/os`, incus-osd's default, and the texts name that server. A virtual cluster is pinned, [Releases](2026-12-29-incusos-releases-design.md), so its update is refused until a test offers it a release. The refusal names `c.Offer` and the help of `virga incusos update`, which has such a test to copy.

| Gate | Refuses when |
|---|---|
| `every member is online, answers on its IncusOS API and is ready` | a member is down, still starting or not ready. It passes an `Evacuated` member, which the gate below judges, and a `Blocked` one once a stage began: an earlier run began a member's check, `Plan.Began`, or a member has staged a release it doesn't run. An update abandoned mid-stage can then be started again. It passes an `Evacuating` member once an earlier run began its evacuation, and a `Restoring` one once an earlier run began its reboot. It doesn't ask a member whose `reboot <member>` an earlier run began to be read or ready, since a resume may find it down. Without the member list it passes a roll that is rebooting a member, below. When it fails with a member that this update left `Evacuated`, or may have, it gives the ways on of the reboot's step 4. |
| `the members agree on provider and channel` | two members differ in provider, server or channel, and would update to different releases |
| `no member is evacuated` | a member is `Evacuated`, as a reboot that didn't finish leaves it, and names `virga incusos reboot <member>`, which finishes that reboot. It passes a member whose evacuation an earlier run of this update began, and without the member list a roll that is rebooting a member. |
| `the provider offers a release` | the target is unknown, unless `--stage-only`, or the offer is one of the two that refuse. It judges the offer the plan was built from, so a resume keeps the first run's. |
| `whether each member has to reboot is known`, within 10 seconds | a hook couldn't tell it, when the update was planned, of a member that runs the target and that no hook was known to need rebooted, and on the live model still can't. linstor can't while the controller's lists weren't read or while the member's satellite is away, [linstor](2026-12-29-module-linstor-design.md). The refusal has each reason once, then `Run the update again`. Or such a member has to reboot by now, which refuses at once, since this plan lacks that reboot: `node-2 has to reboot, which this update was planned without: <why>. Run the update again`. It holds once each of these members is known to need none, as the plan has it. The other members aren't asked about again. The gate is in the plan only when a hook couldn't tell, and with `--stage-only`, which reboots no one, only when there is nothing else to do. It refuses at once where the plan has no order among its members either, which it can't get any more. A resume doesn't have it, since the first run got past it. |
| `the order among members holds` | the hooks' constraints contradict each other, [Operations](2026-12-29-operations-design.md), or a hook can't tell its own. linstor can't while the controller's lists weren't read, and the gate then waits on `LINSTOR is in sync`, [linstor](2026-12-29-module-linstor-design.md), or on the gate above when that has the same reason. An update whose offer is refused has neither, so there this one is refused with the reason, then `Run the update again`. It judges the order the plan was made with, so a resume keeps the first run's. |
| `no node runs incus-linstor` | a node has the application `incus-linstor`. One that isn't a member of a formed real cluster doesn't count, [Real clusters](2026-12-29-real-clusters-design.md). The gate is there only when the linstor module isn't among the modules, as in a `virga` that runs outside a repository. Nothing would wait for `Synced` between two members' reboots then, and the refusal names the linstor module as what is missing. With the module its own gates judge LINSTOR, [linstor](2026-12-29-module-linstor-design.md). |
| `no member reboots by itself after an update` | a member has `auto_reboot` set, with or without `--stage-only`. IncusOS would reboot it as soon as its check staged the update, unevacuated, and Virga never changes a node's update settings. The refusal names the members. |

**What the plan says first,** its summary: `IncusOS goes from <release> to <target> on <members>`, a line for each release the members run, `<member> runs <target> already and has to reboot: <why>` for one that only a hook needs rebooted, then `reboots one member at a time: <members>` in the order of the roll. With `--stage-only` it is `stages IncusOS <target> on <members> and reboots no member`, or that every member has staged it already. The hooks add theirs, what LINSTOR does, [linstor](2026-12-29-module-linstor-design.md), and what each evacuation stops and moves, [cluster](2026-12-29-module-cluster-design.md). The plan's sections are `stage <target>`, `before the first reboot`, one for each member it reboots by the member's name, and `after the last reboot`.

**Before the stage** the hooks' entries that come once, with `--stage-only` too and when every member has staged the target already. An update with nothing to do has none.

**Stage**, one member at a time by name, for each member that hasn't staged the target, every member when the target is unknown:

1. The hooks' entries before the member's check.
2. `check <member>`: `POST /1.0/system/update/:check` on its IncusOS API, which updates its applications at once and stages the OS. It is done once the member has staged the target, or while a check that began after the plan's model was read runs. With the target unknown such a check that finished is done too. A check that ended without staging the target isn't, so a resume checks again. One that finished with a release later than the target is done, and the wait after it reports that.
3. A wait `<member> staged <target>`, 30 minutes for the check and its downloads. It fails at once when a check since the plan's model ended without staging the target: `<member> finished its check and staged <release>, not <target>`, or `<member>'s check ended on: <status>`. After a release later than the target it says how to start over, below, since a resume keeps its target, and `No member was rebooted` before that unless an earlier run began a member's reboot. With the target unknown the wait is `<member> finished its check`, and fails at once on a check that ended any other way.

A check has ended when `last_check` has moved and `in_progress` is false. On a node that doesn't report `in_progress`, it has ended when its status is none of those of a check that goes on, above.

After the last member, a note that Incus restarts on each member as its check updates it, and a wait `every member is online`, 15 minutes, which passes an `Evacuated` or `Evacuating` member whose evacuation an earlier run began. The members behind are `Blocked` for as long as the cluster runs two Incus versions, so the waits after each member's check read that node's IncusOS API, by the second route above while its Incus waits for the others, and not the cluster's member list. Members behind may stage on their own, as they did from 7.7 to 7.8, and their `check` steps are then done already.

`--stage-only` stops here. Its postconditions: every member staged the target, or with the target unknown the members staged one release, and every member is `Online`.

**Roll**, of each member that doesn't run the target and of each that a hook needs rebooted all the same, `incusos.RebootRequirer`. linstor's does so for a member whose satellite is behind, [linstor](2026-12-29-module-linstor-design.md). The plan's model alone settles which members these are, so a resume rolls the same ones. A member that is known to be behind is rolled, whatever else isn't known of it. The gate above asks the hook again of those it can't tell of there, and a postcondition below of every member. Each time it is given the target the plan was made for, since a run's models have no offer and the members can stage a newer release meanwhile. First come the hooks' entries once before the first reboot, then the reboot below for each of these members, in the order among members and with the same entries for either kind. The gates the hooks add for each member's reboot are checked up front with the others.

After each member's restore, and the hooks' entries that follow it, a wait `<member> runs <target>`, 15 minutes, fails at once when the member booted another release: `<member> booted <release>, not <target>. IncusOS may have staged a newer release mid-roll, or the older image was picked at the boot menu`. The roll stops there with the member `Online` and what ran on it back. A resume doesn't evacuate or reboot that member again, so it stops at the same wait, or before it at the member's check.

**An update that missed its target says how to start over,** at that wait and at the one after a check: `Run virga operation abandon and the update again, which brings every member to the newest release`. What the gates of the next update need first is named in between, `Run virga operation abandon, then <command>, then the update again`:

- `incus cluster restore <remote>:<member>` for a member that is still `Evacuated` and has booted again, and `virga incusos reboot <member> once every other member is Online` for one that hasn't. A resume can meet one, when a member rolled earlier has staged a later release by itself, and the others can be `Blocked` then, which a gate of that reboot refuses.
- `virga incusos update --stage-only` with a provider that never says what it offers, unless every member has staged one release that one of them doesn't run.

After the last member a wait `every member reaches the others`, [Environments](2026-12-29-environments-design.md), so what comes after the update can go from member to member. An update that reboots no member has none.

Postconditions, of every update but one with `--stage-only`:

- `every member runs <target>`.
- `every member is online`, each `Online`.
- `what ran on <member> runs again`, for each member it reboots.
- `no member is left to reboot`: asked again on the live model, the hooks know of each member that an update to the target has no reason to reboot it. So an update ends as done only when the next one would find no member to reboot, also one that a command or a person carries out, for which no gate is judged, [Operations](2026-12-29-operations-design.md). It fails with `node-2 has to reboot: <why>. The next update does that`, or with why a hook can't tell. Where no update can reboot the member yet, the hook says what has to come first, `incusos.WaitsFor`, and the text ends with it, `The next update does that once <condition>`, as the gate's does after `Run the update again`. A member can be on its way down when it is asked, so it has the 5 minutes that every postcondition has. It is left out where no module can need a reboot.

Hooks: `incusos.Updater`, once before anything is staged, before a member's check and once before the first reboot. `incusos.Orderer`, the order among members. `incusos.RebootRequirer`, whether a member needs a reboot although it runs the target, and why, or why that isn't known, to which the update adds how to go on. `incusos.Rebooter`, the reboot's, before a member's reboot, after it and after the member's restore. `incusos.Evacuator`, the reboot's too, how a member evacuates. `incusos.RollEvacuator`, how a member is going to evacuate once the roll gets to it, for the plan's notes and summary alone.

## `virga incusos reboot <member>`

Reboots one member and brings back what ran on it. The update's roll is this plan's entries once per member.

| Gate | Refuses when |
|---|---|
| `<member> is a member and answers` | it isn't a member, or its IncusOS API wasn't read: there is nothing to reboot through the API. It passes once an earlier run began the member's reboot, since a resume may find it down. |
| `<member> is online or evacuated` | the member is in any other status. It passes an `Evacuating` member once an earlier run began the evacuation, and any status once one began the reboot. |
| `every member but <member> is online` | another member isn't `Online`, or its IncusOS API wasn't read or doesn't report it ready: the cluster would lose a second member. Incus can list a member `Online` that is gone or still booting, [Assumptions about upstream](../../UPSTREAM.md). Without the member list it passes once an earlier run began the member's reboot, below. When it fails with the member `Evacuated`, or on a resume that can't tell, it gives the ways on of step 4. |
| `no node runs incus-linstor` | as the update's, and only without the linstor module too |

1. The hooks' entries before the reboot.
2. A wait `every member but <member> is online`, 15 minutes, for what the gate of the same name asks. It holds once the member has booted again, since nothing left of its reboot takes it down. Where the member can be `Evacuated` from before this wait, as on a resume that began its evacuation, a wait that runs out says the way on of step 4, but only when its last report has the member `Evacuated` or is that the member list wasn't read. A list that has it in another status leaves nothing to go on from, and a wait that no observation finished says none either, since the resume's gate says it then.
3. `evacuate <member>` through Incus, `POST /1.0/cluster/members/<member>/state` with action `evacuate`. Each instance's `cluster.evacuate` decides whether it moves or stops, and with `auto` its devices do, [cluster](2026-12-29-module-cluster-design.md). A module that implements `incusos.Evacuator` can have every instance stop where it is instead, for one when an app couldn't start on another member. The first that asks for it decides, the request then has mode `stop`, which Incus puts before each `cluster.evacuate`, and the run says `every instance on <member> stops where it is: <why>`. The modules are asked right before the request, on the run's newest model, since the answer can change while a roll goes on. The plan's notes go by the answer for the plan's model. In a roll that model no longer holds once the first member has rebooted, so there a module that implements `incusos.RollEvacuator` is asked in its place. It is given the members that reboot after this one and says what `EvacuationMode` is going to answer at this one's turn. A runbook's line for the step has the mode and the reason by the plan's model. Done once the member is `Evacuated` or has booted again.
4. A wait `every member but <member> is still up`, 15 minutes, which asks the same again, since another member can go down while the evacuation runs. It doesn't hold while the member list can't be read, so a cluster that lost its quorum while the evacuation ran gets no reboot. The step after it observes once more and needs the list too. One that is lost right after the wait held fails the step with no reboot sent, and a resume says how to go on. A run that stops at the wait leaves the member `Evacuated`, a roll's too, and says how to go on: `<member> is still Evacuated. Once the other members are back, go on with virga operation resume. When one of them is lost for good, run virga operation abandon, then incus cluster restore <remote>:<member>, then virga cluster remove <lost member>`. Only that order works. Virga refuses the removal while an operation is unfinished, and while the member is `Evacuated`, since the gate `the database keeps a majority without <lost member>` counts the voters that are `Online`. The remote is the cluster's, since the client's default one can be another. A resume names the abandon whether or not its operation evacuated the member itself, and a new reboot of a member left `Evacuated` says the same without it. Where the member list wasn't read the text has `may still be Evacuated`, since only the list tells.
5. `reboot <member>` through its own IncusOS API, `POST /1.0/system/:reboot`. Done once the member has booted again: the boot's id is another than in the plan's model. Where one of the two has no id, the earliest the live read says the member may have booted has to be after the latest the plan's model says it may have. A virtual member boots again about 10 seconds after the request, so that comparison allows for the reads' own uncertainty and adds no margin. A clock that steps can mislead the times and not the id.
6. A wait `<member> is ready and back in the cluster`, 15 minutes: the node answers, it is ready, and the member is `Online` or `Evacuated`. That is all it proves. Incus 7.8 lists a member that has just rebooted as `Evacuated` before its heartbeat reaches the cluster, `ToAPI` in `internal/server/db/node.go` at 7.8.0, and refuses a change of its state with 503, `Cluster member "<member>" is offline`, until it does, for about 15 seconds on a virtual cluster. The member that is asked may then still lack its event connection to the one that rebooted, and answers 500, `Target cluster member is unavailable`, `EventListenerWait` in `internal/server/cluster/events.go` at 7.8.0. Evacuate and restore therefore ask again every 5 seconds while Incus gives either answer, for up to 15 minutes, and the wait of step 7 keeps a hook's step after the reboot from meeting either. Incus's other answer for that connection, a 500 `Missing event connection with target cluster member`, is final to evacuate and restore. When the wait runs out the member is still `Evacuated`, unless someone restored it by hand meanwhile, and it says how to go on: `See to what the report names and resume the operation, which restores <member>. Once its Incus answers, incus cluster restore <remote>:<member> brings back what can't wait`. Incus refuses the restore of a member it can't reach. It restores one that is `Online` too, as after a readmission, and starts what ran there and is still down. On a resume whose earlier run began the restore the text leaves out `, which restores <member>`, since a restore that ended with the member `Online` is passed over whether or not all that ran there came back. The text can't tell a restore by hand, and still speaks of the resume that restores the member then. Once an earlier run finished the restore, `Plan.Finished`, it says nothing. A restore whose answer was lost counts as finished too once its `Done` holds, whether or not all that ran on the member came back.
7. A wait `<member> and the others reach each other`, 15 minutes: the member passes a request to every other member that is `Online`, and each of those to it, asked as [Environments](2026-12-29-environments-design.md) says, so a hook's step after the reboot can go through the cluster. The member itself is asked whatever its status, `Evacuated` in the ordinary case. Another member that is `Offline`, `Evacuated` or `Blocked` isn't waited for, so on a resume of a roll the wait of a member done earlier holds while a later one is down. When it runs out it says how to go on as the wait before it, with another condition: `Through a member that reaches it, incus cluster restore <remote>:<member> brings back what can't wait`. The member that is asked passes the restore's request on as it does this wait's, so one that doesn't reach the other can't restore it either.
8. The hooks' entries after the reboot. A module with an instance on the member that has to run before the others there adds `incusos.ReadmitStep` first, `readmit <member>`: the action `restore` with mode `skip`, which makes the member `Online` and starts nothing itself. Incus starts no instance on a member that is `Evacuated`, and Virga can't put a step between two starts of an ordinary restore. On a member that is `Online` Incus starts what ran there by itself once it finds a storage pool it missed at its own start, [Assumptions about upstream](../../UPSTREAM.md), which can be before the restore below. Done as that restore is.
9. `restore <member>` through Incus, action `restore`, which brings back what the evacuation moved or stopped. Done once the member is `Online` and has booted again. A member that was readmitted is that before its restore, so there the step has no `Done` and the record decides whether it ran, [Operations](2026-12-29-operations-design.md), also on a resume whose hooks leave the readmission out.
10. The hooks' entries after the restore, for what the restore leaves stopped and for a wait that mustn't keep down what ran on the member.
11. A wait `every member reaches the others`, [Environments](2026-12-29-environments-design.md). The update has it once, after its last member. When it runs out the work is done, and the error says so: `<member> has rebooted and is restored. Only this wait is left`, and an update's `every member runs <release>. Only this wait is left`.

An evacuation and a restore take as long as Incus takes. Virga waits for Incus's own operation and says every 15 minutes that it still runs, `the evacuation of <member> still runs`. A wait that breaks off goes on as long as Incus still answers for the operation. The 15 minutes of evacuate, reboot and restore bound what comes after `Do`, the time until `Done` holds, but for the restore of a readmitted member, which has no `Done`.

A resume that finds the member `Evacuating` asks for nothing and waits for the evacuation under way, `<member> is evacuating already, waiting for it`, for as long as reads of the member's status answer. It gives up once none has answered for 15 minutes, and fails when the evacuation ends with the member anything but `Evacuated`. [Limitations](../../ROADMAP.md#limitations) has a member that dies meanwhile. One it finds `Restoring` has the 15 minutes of step 6. An Incus that restarts in the middle of either takes the change back, `Evacuating` to `Online` and `Restoring` to `Evacuated`, `evacuateReconcileState` in `cmd/incusd/api_cluster_evacuation.go` at 7.8.0.

A member's entries are tied to this reboot by its boot: once it has booted again since the plan's model, both waits before the reboot hold and the evacuation is done, and only then does the restore count. A resume therefore goes on from where the member is.

A resume can also meet a cluster that gives no list of its members, since the member that reboots can be the remote's only address, or one of the voters a majority needs. Once an earlier run began a member's reboot, and evacuated no other since, the gates that go through the members pass without the list. Nothing left takes a member down before a wait has read it, since the first one, `every member but <member> is online`, goes on until the list is there. At any other point the gates refuse, a resume that would stage or evacuate included.

A member left `Evacuated` by a reboot that was abandoned is finished by `virga incusos reboot <member>`, its evacuation shown done already. The member that LINSTOR's controller runs on is the exception. Its controller is stopped with it, so the lists that linstor's gates judge can't be read, and they refuse and name `incus cluster restore <remote>:<member>`, [linstor](2026-12-29-module-linstor-design.md).

A reboot or a roll that is abandoned between a member's readmission, step 8, and its restore leaves the member `Online` without what ran on it. What moved runs on another member, as the apps of the controller's member mostly do, and what stopped on it is still stopped, unless Incus started it as step 8 says. `incus cluster restore <remote>:<member>` brings both back.

Restore comes after the hooks of step 8 on purpose. A start fails while its storage isn't ready, and LINSTOR's hook waits for the satellite and for sync first.

Postconditions: the member is `Online`, and every instance that ran on it before runs again, on it or elsewhere.

The cluster module takes part in the reboot, [cluster](2026-12-29-module-cluster-design.md): `incusos` can't read the instance list, since `cluster` imports it.

The update's roll prefers the members that don't vote first, then the voters, the database leader last, each group by name, and the modules that implement `incusos.Orderer` constrain it, [Operations](2026-12-29-operations-design.md).
