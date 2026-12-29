# Releases

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

A release is one IncusOS version, a timestamp such as `202612151427`, with the OS image and every application published under it: Incus, `incus-linstor`, `incus-ceph` and the rest. A virtual cluster runs exactly one release until a test updates it.

## What IncusOS does

Checked against `incus-osd` at `f64ffc4`.

- A node reads `<server_url>/index.sjson` from its provider and verifies the S/MIME signature against the root CA embedded in its image. Only upstream can sign an index a stock image accepts.
- It takes the first entry that carries its update channel. There is no way to ask for a version.
- It downloads each file from `<server_url>/<version>/<filename>` and checks the `sha256` the index gives.
- The install image holds no applications. A node downloads them on its first boot, even with `check_frequency: never`.
- An update check applies application updates at once and restarts them. Only the OS update waits for the reboot.
- When no entry carries the node's channel, the provider offers only the entry of the release the node is running.
- Upstream lists three stable releases at a time, about three weeks.
- Its index has three channels, `daily`, `stable` and `testing`. A promotion adds a channel to a build, so every stable release is on `testing` and `stable`. A daily build isn't promoted and is on `daily` alone, and the index listed three of them at a time in December 2026.
- It checks the index's signature and nothing else about its age: nothing in incus-osd reads a release's publish time. An index a few days old is accepted while its certificates are valid.

## The pin

Every virtual node is seeded with an update channel of Virga's own, `virga-pinned`, which no release carries. The provider then offers the node its own release and nothing else, so its applications come at the version of its image and no check ever finds an update.

```yaml
# update.yaml
auto_reboot: false
channel: virga-pinned
check_frequency: never
```

An environment's release is the one `--release` or `VIRGA_RELEASE` names when it is created, else its topology's, else the newest on `stable`. A test run can name another channel to take the newest of, `VIRGA_CHANNEL`, [Virga's own tests](2026-12-29-own-tests-design.md), and a channel upstream's index lacks fails with a line that names the channels it has. The release is recorded with the environment and is an input to the `installed` layer's key. Another can be asked for later, [Environments](2026-12-29-environments-design.md). Any release upstream still lists can be pinned, on any machine. Whether a daily build installs under the pin as a stable release does hasn't been seen yet, [Phase 8: system tests in CI](2026-12-23-phase-8-system-tests-in-ci-design.md).

The recorded release, `user.virga.release`, is the one the environment was installed on or last restored to, [Layers and the cache](2026-12-29-layers-design.md). An update doesn't change it. A reinstall sets it to the release the other nodes run, [Faults](2026-12-29-faults-design.md).

After a node's first boot the engine reads the version of each application from the IncusOS API and fails the install when one differs from the pinned release. The error says to try a newer Virga, because it means upstream changed the fallback the pin rests on.

## The release store

The engine keeps releases in a store on the machine that runs Virga, one directory per release. It holds the files a virtual cluster needs for the host's architecture, each checked against its `sha256`, and two kinds of signed index, below. A file is downloaded once, when an environment first needs it. It is on the disk before it gets its name, so a power cut leaves none half written, and one whose size isn't the index's is downloaded again. The raw image is downloaded for `virga incusos media` alone, for the architecture it builds for, and takes 3.9 GB with its compressed copy. The OS image's manifest, which lists its packages and their versions, is fetched when the version of a package in a release is asked for.

| Index | What it is |
|---|---|
| `index.sjson` | the newest signed index that lists the release, replaced whenever upstream's index lists it |
| `newest-<channel>.sjson` | the index in which the release was the newest on that channel, one for each such channel. It is written when a fetched index shows the release so, and never replaced by one that doesn't. |

A fetch overwrites the first, so the second is what lets an update target a release that is no longer the newest, below. A release's directory that holds `index.sjson` alone works unchanged: that index counts while it shows the release as the newest on the channel, and a fetch whose index no longer does keeps it under the second name before it replaces it.

A release upstream has pruned stays usable for as long as its directory is in the store. The store is plain files, and copying a release's directory into another machine's store is all that moving it takes.

## The mirror

Nodes never reach upstream. The engine serves the store on the test LAN over plain HTTP, the index and the files unchanged, and `provider.yaml` points every node at it:

```yaml
# provider.yaml
name: images
config:
  server_url: http://<mirror>/os
```

Plain HTTP is enough: the index is signed and every file is checked against it. For an install the mirror serves the release's `index.sjson`. For an update it serves the index in which the release is the newest on the channel it is offered on, below.

The mirror is part of the Virga process. It listens on the test bridge's address, and only while nodes install, or until the end of a test that offers a release: a node with its applications installed and `check_frequency: never` skips the check at boot, so nothing asks for the mirror between runs. A mirror that runs in an instance on the test LAN comes with support for a remote Incus server, see Further work.

## Updating in a test

A test moves a virtual cluster to another release in two steps. First it offers the release, `c.Offer(t, release)`, [The harness](2026-12-29-harness-design.md), which is the engine's `install.Offer`:

1. It stores upstream's index for the release when upstream lists it, and otherwise goes by the stored one.
2. It takes the channel on which the store holds the release as the newest: `stable`, else another channel the release's index lists it on. A stable release is offered on `stable` and a daily build on `daily`. A release that was the newest on none of them in any index the store holds is refused, since no node would take it: `release <version> is in no index in the store at <dir> as the newest on <channels>`, with the channels that were tried, `stable or daily` for a daily build.
3. It starts a mirror on the environment's bridge that serves the index in which the release is the newest on that channel.
4. It gives each node that isn't lost the mirror's `server_url` and that channel through the IncusOS API, `PUT /1.0/system/provider` and `PUT /1.0/system/update`, each document read first and sent back whole, since a `PUT` replaces it. The provider's URL changes along with the channel, because the mirror listens on a free port each time.

The mirror serves until the test that called `harness.Start` ends, so an offer made in one step serves the steps after it. Then the update operation runs as it would on a real cluster, its target what the nodes' provider offers, [incusos](2026-12-29-module-incusos-design.md).

The mirror can't write an index, so the target has to be the newest release on its channel in some index the store holds. A release upstream has since superseded can be offered when the store fetched it while it was the newest, and not otherwise. An update test installs the newest stable release older than the release under test and updates to the release under test, [Virga's own tests](2026-12-29-own-tests-design.md). When the release under test is the newest on its channel, upstream's current index allows the update and nothing kept from an earlier run is needed.

## On a real cluster

Virga never changes a real node's provider, channel or any other update setting. Its update operation works with whatever the cluster's own provider offers, and refuses a member that would reboot by itself once it has staged an update, [incusos](2026-12-29-module-incusos-design.md).

Virga plans such an update from upstream's index, and builds a real node's install image from a release the index lists, so it verifies the index's signature before it uses one for either:

- **Against upstream's root.** The certificate `Incus OS - Root E1` is embedded, as Operations Center embeds it, [Assumptions about upstream](../../UPSTREAM.md). Virga checks the chain to that root and not which update CA is below it. It checks in Go, so the workstation needs no `openssl`.
- **At the workstation's time,** as a node does, so verifying needs a right clock and a signer's certificate that hasn't expired. Nothing checks how old a signed index is.
- **An index that doesn't verify** counts as one that couldn't be read. The update then has no target and takes `--stage-only` alone, [incusos](2026-12-29-module-incusos-design.md), and `virga incusos media` fails. A provider with an `update_ca` of its own gets the same.
- **A virtual cluster's index isn't verified by Virga.** It is upstream's own bytes or a test's, and the nodes verify it.
