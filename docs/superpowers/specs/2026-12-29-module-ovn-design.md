# ovn

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

The ovn module reads the cluster's OVN, judges it, names its centrals as infrastructure, and takes OVN through a join, a member's reboot, an OS update, a power-off and a power-on.

A repository that uses OVN lists `ovn.Module{}` with incusos and cluster, whose parts it reads. `examples/cluster-ovn` is one. The module has no section in the topology, since the cluster says all it needs: its centrals are the ones `network.ovn.northbound_connection` names. A lost node can't take that key with it. While it is unset the module adds nothing to any operation.

## What runs where

- **A chassis runs on every member.** IncusOS has it as its OVN service, `PUT /1.0/services/ovn`, which starts Open vSwitch and `ovn-controller`. The service needs the addresses of the southbound database.
- **A central is an instance of yours,** with the northbound and the southbound database and `ovn-northd` in it. IncusOS runs none itself. Where the centrals run and what installs them is your repository's to decide.
- **Three centrals on three members** is what the module is made for. Each database is a raft of its own, and it takes writes while most of its servers are up. With three, one member can be down.
- **Each database has to be a raft,** that of a single central too. A standalone one has no `cluster/status`, so it reads as unread, and every power-off, reboot and update is refused.

OVN comes up in this order, once every member has joined:

1. The centrals' instances, with OVN's packages in them.
2. Each member's OVN service, with the southbound addresses of the centrals.
3. `network.ovn.northbound_connection`. Incus connects each member to its own Open vSwitch when the key is set, and refuses the key while a member has none: `Failed to connect to OVS`.
4. The uplink and the networks on it.

That is the layer `platform` and no part of a bootstrap, since no join needs OVN. The module brings the second step, for a module of your repository to put between its own:

```go
// package ovn
// ServiceEntries adds a step for each member of c that switches its OVN service on, with the southbound database that southbound gives once the first of them runs.
func ServiceEntries(p *plan.Plan, c *model.Cluster, southbound func(ctx context.Context, a *plan.Action) (string, error))
```

- **Each step is** `enable <member>'s OVN service`: read the service, `GET /1.0/services/ovn` on the member's IncusOS API, and send it back by `PUT` switched on with that database, every other field as the member gave it. A tunnel address and a protocol that are unset stay so. IncusOS then takes the address of the interface with the role `cluster`, and Geneve.
- **A member that works is left alone,** since IncusOS answers any `PUT` with `enabled` by restarting `ovn-controller`. That is a member whose service is on with that database, which was a chassis as the plan was made, by `ChassisOn`, and whose step no earlier run of the operation began.
- **Every other member is sent the settings.** So each one is while the key is unset, the chassis weren't read or the centrals run outside the cluster, and on a resume each whose step an earlier run began, also when it finished there.
- **A `PUT` that failed leaves the settings stored,** [Assumptions about upstream](../../UPSTREAM.md). The service then reads as on and may not run, and IncusOS can't switch it off again when Open vSwitch didn't start. So nothing is taken back. A resume sends the settings again, and so does a new operation, unless the member was a chassis before and its row still stands.
- **The error of a `PUT` has the status alone, and two ways on:** `PUT /1.0/services/ovn on node-1's IncusOS API was answered with the status 500, and the answer's text is left out, since it can have the settings and their TLS key. A reboot of the node starts Open vSwitch, if that is what failed. incus admin os service edit <remote>:ovn --target node-1 sends the settings by hand and shows IncusOS's reason`. For a node that isn't a member yet the command is `incus admin os service edit <remote>:ovn with a remote of node-4's own`. One that got no status says why, and quotes no answer either, [Logging and error reporting](2026-12-29-logging-and-errors-design.md).
- **`southbound` is asked once in a run at most,** by the first step that runs. When it fails or gives no database the step fails and nothing was sent.
- **The module adds nothing to a node's seeds.** The service wants the centrals' addresses, which a virtual cluster has only once its LAN is made, and a node that joins needs the step anyway. A real node's seeds can switch the service on by `hardware.services.ovn`, [The topology](2026-12-29-topology-design.md).
- **IncusOS's own control plane isn't used.** The action `ovn-initialize` of its application `incus` makes three centrals, and sets the key before it switches a service on. On a cluster that never had OVN it fails there, with the refusal above. Seen on release 202612240411, [Assumptions about upstream](../../UPSTREAM.md).

## What it observes

- The centrals, one for each address in `network.ovn.northbound_connection`: the instance that has the address, its member and the networks its NICs are on.
- Both rafts on every central, by `ovs-appctl --timeout=5 -t /run/ovn/ovnnb_db.ctl cluster/status OVN_Northbound` and the same for the southbound database, `ovnsb_db.ctl` and `OVN_Southbound`: the status, the leader and the servers' addresses.
- Every chassis the southbound database lists: its name, its host name and its tunnel addresses.
- Per node of the model: its host name, and its OVN service, whether that is on, its database, its tunnel address and protocol, and whether it has a TLS key.
- Every OVN network of every project, with its uplink, and per member that is `Online` the status Incus gives it there and whether its port to the uplink is there.

The nodes, the networks and the instances are read side by side, then the centrals and after them the chassis. Each node and each central has 30 seconds of its own. The list of the networks and every member's reads of them share one 30 seconds. What can't be read is recorded with the reason, and the rest is read all the same. Without a formed cluster the part has the nodes alone.

- **A central's instance is looked for as LINSTOR's controller is,** [linstor](2026-12-29-module-linstor-design.md): by one request over all projects, `default` before the others, from the run's earlier observation while the key is the same and the cluster lists the instance. So a central that is stopped later in a run, or whose operation is resumed, is still known.
- **An address in no instance** is a stopped central or one that runs elsewhere. Where at least one other address is found it counts as stopped, `no running instance has the address 10.0.0.103`. Where none is found and every instance that runs and may have an address showed one, the centrals run outside the cluster, `outside`.
- **An instance may have an address** when one of its expanded devices is of the type `nic`, `infiniband` or `pci`, the last for a network card that is passed through. Any other is passed over. A device of the type `usb` doesn't count, since a virtual machine with a USB token in it would then block every power-off. So a central that shows no address and has its network behind a USB adapter goes unnoticed.
- **Centrals that are all stopped read as outside the cluster** while another instance runs, unless this run or its operation's record knows their instances. Nothing tells the two apart.
- **While no instance runs nothing settles where the centrals are.** Each counts as stopped then, so `OVN is complete` refuses a power-off, a reboot and an update, also with the centrals outside. One instance that runs and shows an address settles it.
- **An instance that runs and shows none of the addresses it may have** may be a central, as a virtual machine whose addresses Incus can't tell. Where none of the addresses is found it then isn't known where the centrals run, and each has the reason `default/vm runs and shows no address, so it may have 10.0.0.101 or 10.0.0.102 or 10.0.0.103. Stop it, or have Incus see its address, as with the incus-agent in a virtual machine`. So with the centrals outside one such instance refuses a power-off, a reboot and an update until it is stopped or shows an address.
- **The commands run in the central through Incus's exec API,** over a websocket, which leaves no file on the member. Incus's own OVN client lives under `internal/` and can't be imported. Generated libovsdb bindings are for later, [Further work](../../ROADMAP.md#further-work).
- **The chassis come from one central,** the first whose southbound database has a leader, by `ovn-sbctl --no-leader-only --format=json` on its local socket. A database without a leader refuses the connection.
- **The service's TLS key is read and never kept.** IncusOS gives `tls_client_key` in clear. It reaches no model, record, log line or error, and neither does `network.ovn.client_key`, [The model and checks](2026-12-29-model-and-checks-design.md).
- **A network's port to its uplink** is a veth Incus puts on the uplink's bridge as it starts the network, `incusovn<id>a`. The module looks for it in the bridge's `upper_devices`, `GET /1.0/networks/<parent>/state?target=<member>`. The veth is gone after a boot. Where the uplink's `parent` is no bridge there is nothing to look for, and the status alone is judged.
  - **An uplink with a `vlan`** has the port only where its `parent` filters VLANs, `vlan_filtering` in the bridge's state. Elsewhere Incus takes the VLAN's own device, which is no bridge, so there is nothing to look for either.
- **A network's status on a member and an uplink's `parent` there** come from the network's own `GET /1.0/networks/<name>?target=<member>`. In a cluster the list of all networks gives neither, with a target too, and tells only which networks there are and the status each has in the cluster.
- **A network whose creation failed on a member is started nowhere as the members boot,** nor is one whose creation isn't done. The list has them as `Errored` and `Pending`. Neither has a port to look for, and an uplink that only such networks use isn't counted among those of its bridge.

## Checks

| Check | Holds when |
|---|---|
| `RaftComplete` | On every central both databases say `cluster member`, name a leader and list as many servers as the key has addresses. A central that wasn't read fails it with the reason. |
| `HasLeader` | Each database has a leader by the word of any one central, which can be another one for each of the two. It is what a change to OVN needs, and holds with one of three centrals down. |
| `ChassisComplete` | Every member has its OVN service on and a chassis of its host name, and no chassis is of a host that is no member: `OVN lists the chassis 3fb7e1d5-… of node-3.virga.test, which is no member. Remove it with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-… in a central`. A node that has its service on, as a join that failed leaves it, would register the chassis again, so of that one it says `OVN lists the chassis 3fb7e1d5-… of node-3.virga.test, which is no member yet and has its OVN service on. Finish its join, or switch the service off and remove the chassis with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-… in a central`. While the host name of a member isn't known no such chassis is named, since it could be that member's. |
| `ChassisOn(member)` | the first half of `ChassisComplete` for one member |
| `NetworksStarted` | On every member that is `Online` no OVN network is `Unavailable`, and each has its port to the uplink. |
| `NetworksStartedOn(member)` | the same for one member, which has to be `Online` |

- **`ovn.raft`, `ovn.chassis` and `ovn.networks`** are the checks the module lists as commands, `RaftComplete`, `ChassisComplete` and `NetworksStarted`, [Command line interface](2026-12-29-cli-design.md).
- **Without a formed cluster every check fails,** as it does when what it needs wasn't read, and while `network.ovn.northbound_connection` is unset.
- **`Created` doesn't say that a network has started.** Incus starts a member's networks before its instances. After a power-off no central answers then, and the first try fails as Incus loads the network. That failure leaves no warning. Incus tries again every minute, and until a try works the status goes by whether a central answers the member:
  - **While none does it is `Unavailable`,** since Incus can't load the network. It refuses to start an instance on it then.
  - **Once one accepts the member's connection it is `Created`,** before the network has started. The member's apps start then and reach each other, and nothing on the uplink. Only the port tells that.
  - **Nothing tells whether a network without an uplink has started,** nor one whose uplink has no bridge, since neither has a port to look for. There `NetworksStarted` can hold up to a minute too early.
  - **A central that has lost its majority accepts the connection too.** So `NetworksStarted` says nothing of the databases, and a power-on and a reboot wait for `RaftComplete` too.
- **`Unknown` is fine.** It is the status of an OVN network on a member that joined after the network was made, for good.
- **A chassis is matched to its member by host name,** IncusOS's `environment.hostname`, which the service hands to OVN. So `ChassisComplete` can't tell the row of a lost node from the one of the node reinstalled under its name. The join refuses that case, below.
- **Centrals outside the cluster's instances aren't judged.** `RaftComplete`, `HasLeader` and `ChassisComplete` fail and say so. The parts below leave out what rests on the three, and a note says it: `OVN's centrals run in no instance of this cluster, 10.0.0.5, 10.0.0.6 and 10.0.0.7, so Virga doesn't judge their databases`.

## The status

`virga ovn status` shows the OVN service of every node, OVN's centrals and the OVN networks, [The module interface](2026-12-29-module-interface-design.md). It reads nothing beyond the observation.

| Column | Value |
|---|---|
| `SERVICE` | `on` or `off`, for the OVN service of the node's IncusOS, and `-` for a node that wasn't read |
| `TUNNEL` | the node's tunnel address and protocol, such as `10.0.0.11 geneve`, and `-` without an address |
| `CHASSIS` | `yes` when OVN's southbound database lists a chassis with the node's host name, `no` when it doesn't, and `-` when the chassis or the host name weren't read |

The lines under the table:

- **`connection`** has the value of `network.ovn.northbound_connection`, or `none, network.ovn.northbound_connection is unset`. When the model says that OVN is outside the cluster, the text ends with `, outside the cluster`.
- **`central`** is there once for each central, in the model's order: `10.0.0.101, the instance ovn-central-1 of the project default on node-1: northbound leader, southbound follower`. A database whose server names itself as the leader is `leader`, one that names another is `follower`, one that knows none is `no leader`, and one that wasn't read is `not read`. A central that Virga read no database of has its reason in the place of both: `10.0.0.101: <reason>`.
- **`chassis`** is for a chassis whose host name no node has. If OVN lists one or more, the line is such as `OVN lists 2 that belong to no node: host-a, host-b`, and if the chassis weren't read, it is `not read: <reason>`. Otherwise the status has no such line. While a node's host name isn't known, the line names no chassis, since Virga can't tell then which chassis belongs to no node.
- **`networks`** names each OVN network with its status, `default/ovn0 Created, default/ovn1 Created`, or `none`, or `not read: <reason>`.

Without a list of the cluster's members, `connection` and `networks` say `not read: <reason>`.

## What it refuses and what it notes

| Gate | In | Refuses when |
|---|---|---|
| `OVN's centrals are known`, within 10 seconds | a power-off, a reboot, an update | It isn't known which instance has an address of the key: several have it, Incus gives no state of one that may, or none is found and an instance shows no address, above. An instance that is broken for good never has a state, so that refusal goes on `Delete it if it is broken for good`. Or one is known now that the plan was made without, which the power-off would stop as an app. |
| `no central is on an OVN network` | as above | A central has a NIC on a network of the type `ovn`: `default/ovn-central-1 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's`. After a power-off neither would come up. While a `Blocked` member has the gates hold, below, a reboot and an update never ask this, since none of their waits does. |
| `OVN is complete`, within 10 seconds | as above | `RaftComplete` fails. The time is for a central that restarts. The gate holds once the model says `outside`, as a plan can be made before a search settles that. In a reboot and an update it asks for less beside a member that is `Evacuated`, whose central may be stopped until its restore: a majority of the centrals up on the other members, as the first wait of a reboot has it, below. So a reboot that was abandoned can be finished, [incusos](2026-12-29-module-incusos-design.md). Where that majority is missing and a central is known to be on the member, the refusal ends in `incus cluster restore <remote>:<member> starts the central that stopped with <member>`. A new operation doesn't know the instance of a central that stopped before it, and names its address alone. While a member is `Blocked` it holds in the two, and so do the other gates on the centrals. An update that was abandoned in its stage leaves one so, and the Incus of the member that waits for it tells nothing of what runs there. |
| `OVN keeps its majority without <member>` | a reboot, an update for each member it reboots | The centrals on the other members are less than a majority: `node-1 runs 2 of OVN's 3 centrals, and the databases take no change while it reboots. Move one to another member`. A member may have at most (n-1)/2 of n centrals, so with all three on one it ends in `Move two to other members`. Where the cluster's members together can't carry all of them that way no move helps, and it ends in `Run three centrals on three members`. That is so of four centrals on three members and of fewer than three centrals. Of the only central it says `node-1 runs OVN's only central, and the databases take no change while it reboots. Run three centrals on three members`. |
| `OVN has a leader`, within 10 seconds | a join | `HasLeader` fails, so the node couldn't become a chassis. |
| `a member has OVN's database` | a join | No other member that is `Online` has its OVN service on, so there is none to take the settings from. |
| `OVN lists no old chassis of <node>` | a join | The node's own service is off, and a chassis has its host name or the address of its tunnels. The refusal is below. It refuses too when the node's service or the chassis weren't read. |

- **Every central on the member counts as lost.** One that stays on its member, by `cluster.evacuate` or by a device that can't move, stops with it. One that the evacuation moves is down while it moves, out and back, and what the members' networks do meanwhile isn't known, [Limitations](../../ROADMAP.md#limitations). So the refusal of the only central doesn't offer `cluster.evacuate=migrate`.
- **A central with a volume on LINSTOR** is refused by linstor's gate `no infrastructure has a volume on LINSTOR`, [linstor](2026-12-29-module-linstor-design.md), in a power-off. A reboot and an update have no gate for one.
- **Other infrastructure on an OVN network is noted,** in a power-off: `default/linstor-controller is infrastructure on the OVN network apps, which comes up after a power-on only once Incus has tried it again, up to a minute after the centrals run`. It works, only later.
- **Centrals outside the cluster's instances are noted,** above. In a power-off the note goes on `If one runs in an instance all the same, it is stopped as an app unless a module names it as infrastructure`.

## Its part in powering off and on

The module names the instances of its centrals as infrastructure whenever it knows them. So a power-off leaves them running and a power-on waits for them, [cluster](2026-12-29-module-cluster-design.md).

**In a power-off** it adds the first three gates above and nothing else. A power-on starts no app before OVN is complete, so a power-off that begins without a complete OVN could leave the apps down. It adds nothing to a resume once a member's power-off began. On a resume before that the apps may be stopped, so a refusal of the three ends in `See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start`. Only the one of a central that is known only now ends in `Abandon this operation and start the power-off again`, since the plan can't change any more.

- **Virga stops no central.** Each goes down with its member, after the apps, and Incus stops a member's networks after its instances.
- **The members after the first take longer.** Once two of three centrals are gone the databases take no change, and Incus waits for one before it lets a network go. In the power-offs seen the first member was off after 2 seconds, and each of the other two after up to 43. The power-off gives a member 15 minutes.
- **LINSTOR's controller and the centrals have no order between them.** Neither may need the other: linstor refuses a central on LINSTOR, and this module only notes a controller on an OVN network.

**In a power-on,** once the infrastructure is running and before the first app starts, three waits:

1. `OVN is complete`, for `RaftComplete`, 5 minutes.
2. `every member is a chassis`, for `ChassisOn` of every member, 5 minutes.
3. `every OVN network has started`, for `NetworksStarted`, 5 minutes. It is the one that takes time, up to a minute from Incus's start, above. An app that starts before it has no uplink. Where the uplink has no bridge the wait tells only that a central answers each member, so an app can start up to a minute before it has its uplink. A start that Incus refuses on an `Unavailable` network is tried again, [cluster](2026-12-29-module-cluster-design.md).

The first two are met too where the centrals run outside the cluster: once the model says `outside`, or while no central's instance is known and the list that `cluster` keeps was made by a power-off, `by_poweroff`, and names no infrastructure. A power-off that passed its gates leaves such a list only with the centrals outside. A list without the mark tells nothing, and the two waits judge as usual. Centrals that show only an IPv6 address at first, before they have the one of the key, read as outside for that look, so the two can hold early. The third still keeps the apps back.

When one runs out it says `No app was started. OVN has to be up first. See to what the report names and resume the operation. incus start starts an app that can't wait`, without its first sentence once an earlier run began to start apps.

## Its part in a member's reboot and in the OS update

An update reboots its members one after the other and calls the same hooks for each. Before the first one it adds the gates above. Once an earlier run began a member's check, its evacuation or its reboot a resume asks none of them, since a central can be unread, stopped or on another member by then, and a refusal would leave the roll stuck halfway. A reboot that finishes a member left `Evacuated` has no evacuation to begin, so there the reboot is the first step that tells. The first wait below judges OVN then, before each evacuation that is left.

1. Before the member is evacuated a wait `OVN is ready for <member>'s reboot`, 5 minutes: `RaftComplete`, `ChassisOn` every member that is `Online`, `NetworksStarted`, and that more than half of the centrals run on other members, as the gate on the majority has it and with its text, since a central can have moved after the gates. So with three centrals on three members no evacuation begins while another central is down, also on a resume, and the member's apps move to members whose networks are up. The exception is a central that goes down after this look, which isn't noticed before the reboot. A central that moved with the evacuation is moved back by the restore and is down while it moves, [Limitations](../../ROADMAP.md#limitations).
   - **Of a member that is `Evacuated` already** it asks only for a majority up on the other members: more than half of the centrals run there, and both databases of each say `cluster member` and name a leader. Its own central isn't asked for. The failure reads `OVN has 1 of its 3 centrals up on other members than node-1, and needs 2 while node-1 reboots: ` and then why each of the others isn't up.
   - **On a resume once the member's evacuation or its `reboot <member>` began** it holds while the member is `Evacuated` or `Evacuating` and once it has booted again, since nothing evacuates it again then. Incus gives these two statuses before it looks at whether the member answers, so one that is off after its evacuation has them too. A member in any other status, `Offline`, `Blocked` or `Restoring` for one, can come back `Online` after an evacuation or a reboot that failed, and is evacuated again. Of that one it asks for the same majority up on the others. An `Evacuating` member is `Online` again when its evacuation fails or its Incus restarts. Where that happens between this look and the step, the step evacuates it without another. With the centrals outside there is nothing left to ask, and it is left out.
   - **Once `reboot <member>` began it has 15 minutes,** as incusos's wait after it has. The member can be booting still and be the remote's only address, and no wait holds without the list of the members. When it runs out it goes on as incusos's wait for that boot does, [incusos](2026-12-29-module-incusos-design.md): `See to what the report names and resume the operation, which restores <member>. Once its Incus answers, incus cluster restore <remote>:<member> brings back what can't wait`.
2. Once the member is back and before its restore, a wait `OVN has a leader before <member>'s restore`, for `HasLeader`, 5 minutes. The restore starts the member's networks in one try, and moves its apps back onto them. An app whose network didn't start stays stopped. The failure ends as `incusos.BeforeRestore` has it, [incusos](2026-12-29-module-incusos-design.md).
3. After the restore a wait `OVN is ready with <member> back`, 5 minutes: `RaftComplete`, `ChassisOn` every member that is `Online`, `NetworksStarted`. It doesn't ask for the majority on the other members. When it runs out: `<member> is restored, and OVN has to be complete before a member goes down again. See to what the report names and resume the operation`. All three are left out on a resume for a member whose restore was done before another member's evacuation began.

- **A central should stay on its member,** by `cluster.evacuate` or by a device that can't move, such as a volume on a local pool. An evacuation stops those last, after the apps have moved, whichever of the two keeps them.
- **What a reboot costs the apps** was seen on three virtual nodes: between two apps on the other members no packet of 95 was lost, and 4 of 95 to the uplink while the gateway moved from the member to another.
- **The centrals' packages are yours to update, after the members.** `ovn-northd` must not be newer than the members' `ovn-controller`. So the members are updated first, which an IncusOS update does, and the centrals after, one at a time.
- **A release's manifest says which OVN its members run,** as the version of the package `ovn-host`, `1:26.09.0-…` in 202612240411. The centrals take the same series, `26.09`. After its first release a series gets fixes, and a feature only by exception, so a central may have a later one of the same series. While the members run several releases the oldest counts.
- **No check compares the two.** IncusOS's API doesn't give the version its `ovn-controller` has, [Limitations](../../ROADMAP.md#limitations).

## Its part in a join

A bootstrap has none, since the key is unset while its nodes join, and neither has one that is resumed or run again once the key is set. In a join the three gates above, then before the node's storage:

1. `enable <node>'s OVN service`: read the service of the first member by name that is `Online` and has it on as the step runs, and send it to the node with the member's database, protocol and TLS fields. The tunnel address and every other field stay the node's own. They are sent to a node whose service is on with them already too, and again on a resume, since that doesn't say that the service runs. While Open vSwitch is down the `PUT` fails, and the node doesn't join. The TLS key goes from one node to the other within the step, and the run's line names the member and the database, `switching it on with node-1's settings and the southbound database tcp:…`. What a failed `PUT` leaves, and its error, are as in `ServiceEntries`, above.

After the join, two waits: `<node> is a chassis`, for `ChassisOn`, 2 minutes, and `<node>'s OVN networks have started`, for `NetworksStartedOn`, 5 minutes. When one runs out it says `<node> is a member already. See to what the report names and resume the operation`.

- **The service comes before the join,** since Incus starts the cluster's networks on the node as it joins, and connects to the node's Open vSwitch for them.
- **An old chassis keeps the node out.** OVN lets no two chassis have the same tunnel address. A node that was reinstalled has a new chassis name, and `ovn-controller` then only logs `already has encap ip '10.0.0.13' and type 'geneve', cannot duplicate`. Everything else looks well: the join is done, a chassis of the node's host name is listed, and an app on the node gets no address. So the gate refuses: `OVN still lists the chassis 3fb7e1d5-… of node-3, from before it was reinstalled, and node-3 can't become one beside it. Remove it with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-… in a central and run this again`. Once it is gone the node's own is there within a second. With `--no-leader-only` any central takes the command. Without it only the one that leads the southbound database does, and the others answer `database connection failed ()`. From phase 13d on the removal of the lost node deletes it.
- **The address of the node's tunnels** is its `tunnel_address`, and while that is unset the gate goes by the node's own address. IncusOS then takes the one of the interface with the role `cluster`, and gives that role to the management interface when no other has it.
- **With the centrals outside the cluster** the join has neither the gate on a leader, nor the one on an old chassis, nor the wait `<node> is a chassis`. So an old chassis goes unnoticed there.
- **A node whose service was on already,** by its seeds, may have made the row itself. The gate holds for it.
- **A join makes no central.** One for the new node is an instance of your repository. It has to join the databases there are and must never make its own, which would split OVN in two.
- **The cluster's `physical` networks** want an answer for the joining member, their `parent`. That is the cluster module's and comes with phase 13b, [Phase 13b: a node of a plain cluster is replaced](2026-12-28-phase-13-a-node-is-replaced-design.md#phase-13b-a-node-of-a-plain-cluster-is-replaced). Until then Incus refuses a join to a cluster that has one, as the uplink is.
