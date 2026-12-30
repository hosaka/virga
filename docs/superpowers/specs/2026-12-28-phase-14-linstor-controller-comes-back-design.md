# Phase 14: the LINSTOR controller comes back with its database

**Delivers:** the replacement of the member that runs LINSTOR's controller. The controller's database is on a pool of that member's own and is lost with it. A new controller starts with an empty one, which knows none of the volumes that the satellites hold.

- **The database is restored** into the new controller before anything is registered with it. Where a backup is kept is the repository's to decide, and the phase decides what Virga brings for it and what a test takes for one.
- **What a run does with a controller that has a kept database.** An operation that brings the controller in its steps and then calls `linstor.Entries` begins while `storage.linstor.controller_connection` is unset, so it passes linstor's gates before there is a controller, [linstor](2026-12-29-module-linstor-design.md). The nodes that such a controller lists at one of their own addresses are then taken as registered, with their storage pools, on new datasets. The step that creates LINSTOR's storage pool also takes one that is there whatever its kind or its dataset, so a kept `ZFS` one stands in for `ZFS_THIN`. The phase decides what a run does with either. A test of each.
- **The lost member goes from LINSTOR once the controller is back,** by the `virga cluster remove <node>` that phase 13c's note names.

**Proven by:** the node-loss scenario from [Virga design](2026-12-18-virga-design.md) on `examples/cluster-linstor`: the controller's member is lost and removed, the controller is moved in the placement, the root is applied, the database is restored, and the data is intact.
