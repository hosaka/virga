# Phase 10e: apps wait for their pool on LINSTOR

This phase is on hold.

**Delivers:** a guard at each of Virga's starts of an app, so none starts on a member before Incus has found its pool on LINSTOR there. An app that does keeps its volume mounted after a stop, and can't be moved or deleted.

- **The cause,** in Incus 7.8.0, [Assumptions about upstream](../../UPSTREAM.md): a pool on LINSTOR fails to load when Incus starts before the DRBD module is loaded. Incus tries it again every 15 seconds. LINSTOR's satellite loads the module, and an app can start from then on. When Incus's next try then loads the pool, `storageStartup` calls `devicesRegisterPools` for every running instance, and that counts a second mount for the app. A stop takes off one, so the volume stays mounted.
- **To reproduce it,** on a member of a virtual cluster from `examples/cluster-linstor` that doesn't run the controller, with a stopped container on the pool `remote`:
  1. Stop `linstor-satellite`, run `drbdsetup down all` and unload `drbd_transport_tcp` and `drbd`.
  2. Restart Incus, and start `linstor-satellite` 16 seconds later, right after a try that failed.
  3. Start the container at once, and stop it 35 seconds later. `/proc/mounts` still has its volume, and `incus delete` fails with `is still in use`. A container started 45 seconds after the satellite is unmounted and can be deleted.
- **Who starts apps in that window:** a power-on, a member's restore, and the step `start what stopped on <member>` of a resume. The first two wait for LINSTOR and for the pool in Incus, which isn't enough, and nothing waits right before the third.
- **The API doesn't show whether Incus has tried the pool.** It reads `Created` on that member once the module is there, before the try as after it. The phase decides how Virga tells.
- **The way out** on the virtual cluster was to restart Incus and unmount the container's directory by hand. A node on hardware has no way to unmount by hand, since IncusOS has no shell. Whether a reboot of the member clears it wasn't tried.
- **A power-on can end while a pool is `Unavailable` on a member.** A pool on LINSTOR also fails to mount when Incus starts before the controller's instance answers, and it reads `Unavailable` on that member until the next try. The power-on waits until the pools of every member were read, and not until they are `Created`. Seen once on `examples/cluster-linstor`: the mount failed on node-1 and node-3, the power-on ended 13 seconds later, and `cluster.Healthy` failed with `pool remote is Unavailable on node-1, pool remote is Unavailable on node-3`. The app ran on node-2, where the pool read `Created`. Because of it the scenario `TestAppRunsOnLINSTOR` waits for the pools of each member before it checks `cluster.Healthy`. The phase decides whether the power-on waits for the pools, and the scenario then checks at once again.

**Proven by:** a test of each of the three starts, and the steps above with Virga starting the app, which can then be stopped and deleted.
