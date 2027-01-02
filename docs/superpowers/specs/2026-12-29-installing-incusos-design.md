# Installing IncusOS

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

## The medium

A node installs from two volumes, both attached as ISO images:

| Volume | What it is | How many |
|---|---|---|
| the install image | the release's `image-iso` file from the release store, unchanged | one per release in the environment, shared by every node, read-only |
| the seed image | an ISO 9660 image labelled `SEED_DATA` with the node's seed files at its root | one per node, a few KiB |

IncusOS reads its seed from a device with that label when one is present, and upstream tests this path. The engine detaches both volumes after the install, as upstream requires for a seed device it didn't write itself.

The other medium, the raw image with the seeds in its seed partition, is what a USB stick gets. `virga incusos media` builds it, [incusos](2026-12-29-module-incusos-design.md). The seed partition is the second entry of the image's GPT, labelled `seed-data`, 100 MiB from byte 2148532224 in upstream's layout. Virga reads the entry from the image and writes the seeds there as a tar, from the partition's first sector on. It fails on an image whose second partition has another label, and on seeds larger than the partition.

One system test installs a node from such an image, so that path stays proven. Virga reaches the host through the Incus API alone, so the test imports the image as an ISO volume and attaches it with `io.bus=nvme`, which makes it a disk and not a CD-ROM. The host refuses every write to that disk, though the node takes it for writable, [Assumptions about upstream](../../UPSTREAM.md).

## The seeds

Every seed is built from IncusOS's own Go types in `incus-osd/api/seed` and validated before anything boots. A seed file is `<name>.yaml` or `<name>.json`. IncusOS silently ignores a `.yml` file on a seed device. These are a virtual node's, and `<...>` comes from the topology and the environment. [incusos](2026-12-29-module-incusos-design.md) has a real node's.

`install.yaml`:

```yaml
target:
  id: scsi-0QEMU_QEMU_HARDDISK_incus_root
```

The target has to be named because a node has data drives too.

`network.yaml`:

```yaml
dns:
  domain: <domain>
  hostname: <node>
  nameservers: [<gateway>]
time:
  timezone: <timezone>
interfaces:
  - name: uplink
    hwaddr: <pinned MAC>
    addresses: [<address>/24]
    routes:
      - to: 0.0.0.0/0
        via: <gateway>
    roles: [management, cluster, instances]
```

`incus.yaml`. No defaults, because bootstrap creates storage and networks itself and a joining node may have none:

```yaml
apply_defaults: false
preseed:
  certificates:
    - name: virga
      type: client
      certificate: <the environment's client certificate>
```

`update.yaml` and `provider.yaml` are in [Releases](2026-12-29-incusos-releases-design.md).

`applications.yaml` lists `incus` and then what the modules add, each application once and in the order of the module list. A module adds to a node's seeds by implementing `module.Seeder`:

```go
// package module
type Seeder interface {
	Seeds(t *topology.Topology, node string) Seeds
}

type Seeds struct {
	Applications []string
	Interfaces   []string
}
```

linstor adds `incus-linstor` to every node, the diskless ones as well, when the topology has its section, [linstor](2026-12-29-module-linstor-design.md). Every install takes the modules' part: a build of `installed`, `virga env reinstall`, a harness's `c.Reinstall` and the media of a real node, [incusos](2026-12-29-module-incusos-design.md). A module can be asked for a node the topology doesn't list. What the modules add is in the key of `installed`, [Layers and the cache](2026-12-29-layers-design.md).

`Interfaces` are the names of the network devices that a module needs on the node, such as the parent of a `physical` network, [cluster](2026-12-29-module-cluster-design.md#the-networks-of-the-section). `module.SeedsOf` has each name once. What a name means depends on the kind of node, and the field's doc comment says so:

- **A virtual node has one interface, and it takes the name.** `network.yaml` above has `uplink`, which is the name when no module gives one. When the modules give two different names, every build of a virtual environment from the topology refuses before it creates anything: `the modules name the interfaces br0 and br1 for node-1, and a virtual node has one interface`. The nodes of an environment also have one name for it, so the build refuses in the same way when the modules give another name for one node than for another: `the interface has the name br0 for node-1 and br1 for node-2, and the nodes of a virtual environment have one name for it`. When one of the two names is `uplink`, the refusal adds that it is the default name, which a node has when no module names its interface. A reinstall of one node, `virga env reinstall` or a harness's `c.Reinstall`, refuses when the name differs from the one that the environment was installed with, since the node would then differ from the others.
- **A real node can have several.** Each name must be an interface, a bond or a VLAN in the node's `hardware.network`, and `virga incusos media` refuses a node that lacks one, [incusos](2026-12-29-module-incusos-design.md). It passes over a node without `hardware.network`. IncusOS gives Incus a device of that name for each of the three kinds, [Assumptions about upstream](../../UPSTREAM.md).

## Installing a node

1. Stop the machine if it runs and restore its system from its `empty` snapshot: its root disk, TPM state and firmware variables. IncusOS refuses to install over an earlier install. Its data drives stay as they are: an install from `empty` had them brought back by the layer's restore already, and a reinstall keeps them, [Faults](2026-12-29-faults-design.md).
2. Attach the install image with `boot.priority=10` and the seed image, and start the machine.
3. Wait for the agent, which comes up within a minute of a boot. Fail as soon as the console log shows `Unable to determine SecureBoot state`, with an error that names the host's Secure Boot setting, [The substrate](2026-12-29-substrate-design.md). After 5 minutes, fail with the console log.
4. Wait for `IncusOS was successfully installed` in the incus-osd journal of the current boot. Fail at once if the machine stops. After 20 minutes, fail with the journal's last 20 lines.
5. Stop the machine, 120 seconds gracefully then by force. Detach both images and start it.
6. Wait until the node answers on its IncusOS API and reports `system_is_ready`. Incus serves that API under `/os` on port 8443 of the node's address, [incusos](2026-12-29-module-incusos-design.md).
7. Check every application's version against the pinned release, [Releases](2026-12-29-incusos-releases-design.md).
8. Give the node's fallback listener a fixed port, 8445, [incusos](2026-12-29-module-incusos-design.md). The `PUT` replaces the whole configuration and is refused without trusted certificates, so the engine reads the configuration, changes `listen_address` and sends it back.

The install itself is watched through the agent, because a node that is installing has no API yet. From step 6 on the engine uses the IncusOS API as it would on hardware.

An install takes about three minutes, so the nodes install in parallel and one failure cancels the others. The `installed` layer is taken after every node has passed step 8 and the cluster's machines have been stopped. A reinstall, [Faults](2026-12-29-faults-design.md), installs one node the same way.
