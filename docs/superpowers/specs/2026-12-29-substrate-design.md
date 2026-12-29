# The substrate

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

The substrate makes the machines a virtual cluster runs on, and nothing else in the engine touches the host. It reaches the host only through the Incus API and never through a host path, so the same code can later drive a remote Incus server.

## The host is a remote named `virga`

Virtual clusters are built on the Incus server behind the remote named `virga`, and on no other. Virga never falls back to `local` or to the client's default remote. `local` is where a user's own machines run, and being the default doesn't make it Virga's to build on.

The user says which server Virga may use by adding the remote once:

```
incus remote add virga unix://
```

Without it, every command that needs a host refuses and prints that command on a line of its own, ready to copy. A command that can reach a real cluster also says how, with `--cluster <remote>`, [Real clusters](2026-12-29-real-clusters-design.md). The same remote later names a remote Incus server.

## Virga touches only what it made

On the host, Virga creates a project and a bridge per environment and, when no pool is given to it, one storage pool. A project `vg-firmware-<id>` is there for 2 seconds while Virga finds the Secure Boot setting, below. Each carries the key `user.virga.owned`. What is inside a marked project is Virga's too. Virga never changes or deletes a project, network, pool, instance or volume outside of that, whatever its name.

## What an environment is made of

| Thing | Settings |
|---|---|
| a project, `virga-<name>` | `features.profiles` and `features.storage.volumes` on, `features.networks` off |
| a storage pool | btrfs, shared with other environments, below |
| a bridge, the test LAN | plays the router: NAT, DNS and DHCP. No IPv6. MTU 9000. |
| one virtual machine per node | below |
| one block volume per data drive | in the project, attached to its node as a disk |

The bridge's name is `vg-` and eight characters of a hash of the environment's name, because an interface name stops at 15 characters.

The bridge has MTU 9000. IncusOS leaves its own interface at 1500, so OVN's tunnels run over 1500, and an app on an OVN network has 1442. The centrals are on the LAN itself, where their rafts settle within seconds, [ovn](2026-12-29-module-ovn-design.md). A fixed lease in `raw.dnsmasq`, one line per instance, keeps the address of anything the configuration reaches by IP across restores.

## One machine per node

```
instance <node>, type virtual-machine, created empty and stopped
  limits.cpu, limits.memory                            from the topology
  security.secureboot: <host setting>
  systemd.credential.fully-enable-incus-agent: "true"

devices
  root      disk  pool <pool>, size 50GiB, io.bus virtio-scsi
  vtpm      tpm
  eth0      nic   network <bridge>, hwaddr <pinned MAC>
  <drive>   disk  a block volume on <pool>, io.bus virtio-scsi, one per data drive
```

- **Secure Boot** depends on the host's firmware, below.
- **The agent.** incus-osd enables incus-agent when the systemd credential `fully-enable-incus-agent` exists. [Real clusters](2026-12-29-real-clusters-design.md) says who may use it.
- **Drive names.** A block volume attached as a disk shows up in the node as `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_<device name>`, so the device is named after the topology's drive and seeds name drives by id, as on hardware. Every disk's bus is pinned to `virtio-scsi`, because the id depends on it. A drive's name is letters and digits, 30 at most: Incus escapes a hyphen in the serial and hashes a longer name. The limit is SCSI's. On `nvme` and `virtio-blk` Incus hashes past 14 characters.
- **The MAC is pinned,** because the node's network seed names its interface by it.
- **An install medium** is a device of its own while a node installs. An ISO volume is attached as a CD-ROM, or on a named bus as a disk, which an install from a raw image needs, [Installing IncusOS](2026-12-29-installing-incusos-design.md).

## Secure Boot is a host setting

IncusOS needs firmware that reports a Secure Boot state, and which value of `security.secureboot` gives it one depends on the firmware the host's Incus ships with. An Incus package that brings its own QEMU and firmware decides it, whatever the distribution under it, and otherwise the distribution's firmware does.

| Setting | What Incus does | Where it works |
|---|---|---|
| `false` | uses its generic firmware, with no keys | Where that firmware has Secure Boot, as on Debian, and as with Zabbly's Incus package, which brings its own firmware, checked on Debian 13. The IncusOS installer enrolls its own keys. Upstream documents this setting for an Incus virtual machine. |
| `true` | uses its Secure Boot firmware | Where the generic firmware has no Secure Boot at all, as on Void Linux. On a host of the first kind it loads Microsoft's keys and IncusOS can't enroll its own. |

- **Virga finds it when it creates an environment,** before anything is downloaded, and stores it in `user.virga.host`. An environment that exists keeps its own.
  - It starts an empty machine on the generic firmware, in a project of its own, and reads the UEFI variables the firmware writes. Firmware built with Secure Boot writes `CustomMode`, and before `BootOrder`. So `CustomMode` says `false`, and `BootOrder` without it says `true`. That takes 2 seconds, and after 30 the create fails. Deleting the project gets another 30, and an error names one that stays behind.
  - The project is deleted before the create goes on, after an interrupt too, which then ends a test run as at any other time. One that a killed process left is deleted the next time, once it is 2 minutes old.
- **A value that is given wins,** and nothing is started: `--secureboot` or `--secureboot=false` at `virga env create`, `VIRGA_SECUREBOOT` for a test run.
- **An Incus without the API extension `instance_nvram`** can't say what the firmware wrote. The setting is `false` there unless it is given, and the log says why.
- **A wrong `false` is detected.** IncusOS's initrd then stops at `Unable to determine SecureBoot state` on the console and the agent never comes up. Install step 3 reads the console log, [Installing IncusOS](2026-12-29-installing-incusos-design.md), and fails with an error that says how to delete the environment and create it again, since it keeps its setting.
- **A wrong `true` isn't.** On a host that takes `false` the firmware then refuses IncusOS's boot loader, the agent never comes up, and install step 3 fails after its 5 minutes with the console log, [Installing IncusOS](2026-12-29-installing-incusos-design.md). Its last lines hold `Access Denied -- rejected probably by Secure Boot`, and no error names the setting.

## Snapshots

A layer is taken with every machine stopped, and a snapshot is refused while one runs: one snapshot of each machine and one of each volume attached to it, all under one name, the layer's name and the first 12 characters of its key, or `empty` for the layer `empty`. A name the machines have already is deleted from every machine before any takes it again. A machine's snapshot holds its root disk, its TPM state and its firmware variables. A restore stops every machine by force, then brings each back to the snapshot. Restoring one doesn't recreate the machine, which would delete its other snapshots. An install restores a machine's system alone, its root disk, TPM state and firmware variables, and leaves its drive volumes as they are, [Installing IncusOS](2026-12-29-installing-incusos-design.md).

## The pool

An environment's machines and volumes are on one storage pool of the host.

- **An existing pool** is named with `--pool` at `virga env create`, or with `VIRGA_POOL` for a test run. Virga uses it and never changes it.
- **Otherwise the pool is `virga`.** Virga creates it the first time it's needed: btrfs, loop-backed, 200GiB, marked as Virga's. A loop file is sparse, so the size is a ceiling. The run prints a line when it creates the pool. Of two runs that both find it missing, the second takes the pool the first created, and waits up to a minute for it to be `Created`.
- **Environments share the pool,** and deleting an environment leaves it. Virga never deletes a pool. `incus storage delete virga:virga` does, once no environment is left.

Virga reaches the pool only through the Incus API and has no code for any driver. The driver decides how fast a layer is taken and restored, so Virga checks it.

| Driver | |
|---|---|
| btrfs | accepted. Snapshots are copy-on-write and instant. |
| ZFS, thin LVM | likely work unchanged. Accepted once a run on each has proven it. |
| `dir` | refused. It copies every disk at each snapshot and restore. |

On a host that runs IncusOS itself Incus refuses loop-backed pools, so only an existing pool works there.
