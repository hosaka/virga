# Phase 1: one machine

**Delivers:** the `virga` host remote and Virga's marks, the pool, a project with the keys of [Environments](2026-12-29-environments-design.md) that this phase needs, the bridge and one machine. The release store and the mirror. Seeds from IncusOS's types and the seed ISO. The install, the pin's guard, and a snapshot and restore of the machine. A library and its system test, with the `just system` recipe that runs it. No CLI yet.

**Proven by:**
- One node installs from the newest stable release, answers on its IncusOS API as ready, and has every application at the pinned release. On this workstation that takes `VIRGA_SECUREBOOT=true`.
- With the default `false` the same install fails at step 3, and the error names the setting.
- A node installed from the previous stable release has its applications at that release, not the newest. This is the pin's guard doing its job.
- The node is stopped, snapshotted, restored and started, and is ready again, which it can't be without its TPM state.
- Deleting the environment leaves no project, bridge, machine or volume of it on the host, and the pool as it was.

**Settles:** Whether the host's firewall lets a node reach the mirror on the bridge. Whether IncusOS reads the seed ISO's plain names, or the seed image becomes FAT, [Dependencies](2026-12-29-toolchain-design.md#dependencies). How far below 4 GiB the memory default can go.

The schema check and the lock on an environment came with phase 2.
