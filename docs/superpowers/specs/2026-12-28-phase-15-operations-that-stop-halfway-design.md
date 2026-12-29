# Phase 15: operations that stop halfway

**Delivers:** fixes to updates, reboots, power-offs and power-ons on LINSTOR and OVN that stop halfway or begin on a cluster that isn't whole. No node is lost for good in any of them.

On LINSTOR through an update and a reboot:

- **An update doesn't start while LINSTOR lacks a member that it reboots.** `LINSTOR is in sync` goes through the nodes that LINSTOR lists, and the gate `whether each member has to reboot is known` asks only about members that run the target. So the update evacuates and reboots such a member and stops at `<member>'s satellite is back`, with the member `Evacuated`. `virga incusos reboot <member>` ends the same way. With the fix a gate of both refuses before anything changed, with the `linstor node create` that registers the member. That command makes no storage pool, and the phase decides what the refusal says of one. A decide test of each.
- **An install of the controller that was cut short is finished before its update is given up.** A resume of such an update can stop at `<member> staged <target>`, when a member staged a later release by itself meanwhile, and says to abandon. The next update is refused by `LINSTOR is in sync`, since the package is half installed and the controller doesn't answer, and that gate says only how to start an instance that is stopped. No text there says to finish the install first, as linstor's own waits do, [linstor](2026-12-29-module-linstor-design.md). The phase decides how linstor adds it to a wait of the `incusos` module. A test of such a resume.
- **A reboot ends although an app was deleted meanwhile.** The postcondition `what ran on <member> runs again` fails with `<app> is gone`, on every resume too, so only an abandon ends the operation, that of an update as well. The step `start what stopped on <member>` leaves such an app alone and says so. The phase decides whether the postcondition does the same. A decide test of an app that is gone.

On OVN:

- **A central that was replaced under another name is looked for.** While the cluster still lists the old, stopped instance, a run takes that for the central at the address, [ovn](2026-12-29-module-ovn-design.md), and doesn't see the new one. A removal deletes the lost central's instance, so this is one that was swapped by hand. A decide test.
- **A power-on names the centrals that are stopped.** A Virga without the ovn module stops them as apps. The next power-on takes them for centrals outside the cluster, so its waits on the databases hold, and the last one, on the networks, runs out and names no central. A decide test of such a list.
- **A power-off that was planned before a search settled that the centrals run outside can be resumed.** Once the apps have stopped such a resume asks for a complete OVN while nothing runs, and is refused. Its plan has no note on the centrals either. A decide test.
- **A member that was evacuated by hand during an update, before its turn, counts as begun.** Its own evacuation is passed over as done. While it is down a resume still waits for every central on behalf of the member before it, and linstor's waits have the same gap. A decide test for each module.
- **The first wait of an update judges a `Blocked` member's chassis and networks.** It goes by the members that are `Online`, and an update that stages nothing has no wait before it that asks for all of them. A decide test.
- **A setup doesn't pass over a member whose last `PUT` failed.** When an operation with `ServiceEntries` changed the database, failed at a member and was abandoned, the service reads as on with the new database and the member's old chassis is still listed. The next operation then takes the member for one that works. A decide test.

**Proven by:** the tests these items name.
