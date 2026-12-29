# Phase 11: OVN

**Delivers:** the ovn module as [ovn](2026-12-29-module-ovn-design.md) has it: its observer, its checks, its centrals named as infrastructure, and its parts in a power-off, a power-on, a reboot, an update and a join.

- **`examples/cluster-ovn`,** an example of its own. `cluster-basic` stays the smallest repository a user can copy, and `cluster-linstor` keeps to storage. No example carries both, so Virga's own tests cover what linstor's and ovn's infrastructure do to each other.
  - IncusOS runs only the chassis. Three centrals run in instances, one on each member, which the example's own module sets up as `cluster-linstor`'s does the controller.
  - The scenario is a bootstrap, an app on an OVN network that reaches another member's app and the uplink, a member's reboot, and a power-off and power-on. It has no update.
- **An area `ovn` of the system tests,** [Virga's own tests](2026-12-29-own-tests-design.md), for what the example doesn't have: centrals in a project of their own, a network without an uplink beside one with it, and a node that is lost, reinstalled and joined again.

Each example is another copy that can fall behind, and this comes before a further one:

- **The test that holds an example to what `virga init` writes misses nothing,** `TestExamplesKeepWhatInitWrites` in `adapter/examples_test.go`. It misses a line that init's template dropped and the example keeps, a module or a layer that init gains, the order of the lines, and init's `cluster_test.go`. Nothing holds an example's values files, `secrets.auto.tfvars.example` among them, to the variables its `variables.tf` declares, and with the fix the test does.

**Proven by:** the area `ovn` and `examples/cluster-ovn` on virtual clusters, the tests these items name, and runs by hand of what no scenario brings about. The module's checks hold on the example once it is bootstrapped, through a member's reboot and through a power-off and a power-on, with its apps reaching each other and the uplink each time. No run had centrals on TLS or on IPv6 addresses, an update of a cluster with OVN, a central that an evacuation moves, or centrals of another series than the members'. What a resume does about OVN rests on unit tests.

- `VIRGA_SYSTEM_ENVS=2 just test system` passed all 40 tests in 49 minutes 30 seconds at `25bccb2`. `TestOVNNodeJoins` took 4 minutes 48 of them.
- `just test example all` passed the three examples in 53 minutes there, `cluster-basic` in 6 minutes 45 seconds, `cluster-linstor` in 31 minutes 59 and `cluster-ovn` in 14 minutes 14.
- By hand on `examples/cluster-ovn`:
  - Without the power-on's wait `every OVN network has started` the scenario failed at its first check. The two apps reached each other, and the uplink answered neither right away nor 32 seconds later.
  - `virga centrals setup` run again took 8 seconds, changed nothing and restarted no database, no `ovn-northd` and no `ovn-controller`.
- `install.sh` in a container with Debian 13, against `pkgs.zabbly.com`. For a series the repository lacks it ended with exit code 3 and left the central's pin as it was, and `apt upgrade` offered no other series. Killed at seven points of the install, it installed everything when it ran again.

**Settles:**
- **The host has nothing to provide for an uplink.** It is a `physical` network on the bridge that IncusOS makes of the node's interface, with the LAN's gateway and ten free addresses. The apps reach the LAN, the internet and each other, with an MTU of 1442.
- **The members' services come before Incus's key.** Incus connects to the member's Open vSwitch as the key is set, and refuses it while that doesn't run. IncusOS's own `ovn-initialize` fails on this, after 107 seconds and with its three centrals left running.
- **How long OVN takes to come up:** 27 seconds for three instances, 13 for the packages in all three at once, 1 for the three services and 10 for the networks and the apps.
- **What a reboot of the member with both databases' leaders costs:** the reboot took 47 seconds. Of 95 packets between two apps on other members none was lost, and 4 of 95 to the uplink.
- **What a power-off does without a majority:** the first member was off after 2 seconds, and each of the other two after 2 to 43. Virga needs nothing for it.
- **What a power-on has to wait for:** the networks and not the databases. Both were complete at the first look, seconds after the last central ran. The uplink came 41 to 55 seconds later, while Incus showed every network as `Created` and had no warning. Only the port on the uplink's bridge tells, [ovn](2026-12-29-module-ovn-design.md).
- **A reinstalled node joins once its old chassis is gone.** Before that the join ended as done, and an app on the node got no address. `ovn-sbctl chassis-del` works in the central that leads alone, so the refusal names it with `--no-leader-only`.
- **Which OVN a member runs** is in its release's manifest, and no API of the member gives it. `pkgs.zabbly.com` has the newest of two series, so the example's centrals take the series of the members, and the members are updated first.
- **A request's error could show the OVN service's key.** Go's HTTP client quotes an answer that isn't HTTP in its error, which went into the record and the log. No error of a request quotes an answer any more.
