# cluster-ovn

A complete small repository whose apps are on an OVN network that spans three IncusOS nodes. Its OpenTofu root makes OVN's central services, the network and two containers on it, and `virga/` tests that root on a virtual copy of the cluster.

It is `examples/cluster-basic` with these added:

- **OVN's centrals,** three instances in `main.tf`, `ovn-central-1` to `-3`, one on each member and each at an address of its own on the members' network. A central has OVN's two databases and `ovn-northd`, which IncusOS doesn't run. Each database is a cluster of its own over the three, and takes changes while two of them are up.
- **The members' network as the uplink,** a `physical` network with the gateway and a range of free addresses for OVN's routers, and the OVN network `apps` on it.
- **Two apps on that network,** `web` and `db`, on two members.
- **A module of the repository's own,** `virga/centrals`, with one operation, `virga centrals setup`. Applying the root alone doesn't bring OVN up, since Incus refuses `network.ovn.northbound_connection` until each member's OVN service is on, and that service wants the databases. So the operation takes these steps, and builds the layer `platform` that every scenario starts from:
  1. It applies the centrals' instances.
  2. It installs OVN in them with `install.sh`, at the series the members run. The first central creates the databases and the others join them.
  3. It switches on each member's OVN service, with the addresses of the southbound database.
  4. It applies the whole root: Incus's setting, the networks and the apps.
- **The members of the three centrals** in the placement file. Give each its own. Once the cluster has networks leave them as they are, since a placement edit replaces an instance and a central keeps the databases on its disk.

The files of the root are of three kinds:

| Kind | File | In a test |
|---|---|---|
| structure | `versions.tf`, `variables.tf`, `main.tf` | copied as they are |
| placement | `placement.auto.tfvars` | copied, and edited by a scenario the way an operator edits it |
| environment | `environment.auto.tfvars`, `secrets.auto.tfvars` | never copied, written for the virtual machines |

`virga/seam.go` names the last two, and `virga/topology.yaml` describes the machines.

`virga test`, from this directory, runs its scenario and keeps the environment and its snapshots for the next run. The scenario, `TestAppsReachEachOtherOverOVN`, starts from a new cluster with OVN up and the root applied. It has `web` reach `db` and the gateway of the members' network, reboots `node-1` with the central on it, and powers the cluster off and on. After each of the two OVN has to be whole and every ping answered at once.

It needs a Linux x86_64 machine with `virga`, `go`, `git` and `tofu` on the path, KVM, swtpm and about 12 GiB of memory for the nodes, and an Incus daemon that `incus remote add virga unix://` has made the remote `virga`.

A run asks these hosts outside:

| Host | For what |
|---|---|
| `images.linuxcontainers.org` | IncusOS, the list of the packages in it, and the images of the centrals and the apps |
| `registry.opentofu.org` and GitHub | the provider `lxc/incus` |
| `deb.debian.org` | the packages that OVN's depend on |
| `pkgs.zabbly.com` | `ovn-central`, `ovn-common` and `openvswitch-common`, from the repository that IncusOS takes its own OVN from |

When Debian's mirror or Zabbly's repository can't be reached, the step `install OVN's centrals` fails with the last lines the script printed in the central it names. `virga operation resume <id>` runs the step again, and `virga test` run again builds the layer from the formed cluster. A repository that answers and lacks the series the members run fails the same step with exit code 3 and `pkgs.zabbly.com has no OVN 26.09, the series the members run. Update the members first`, and nothing installs another series in its place. Then the members are updated first, since `ovn-northd` must not be newer than their `ovn-controller`. A test on an older release of IncusOS can meet it.

The last lines a failed install prints on stderr go into the operation's record and the run's log, in Virga's state directory on the machine that ran it. If you point `install.sh` at a repository of your own, keep credentials out of its URL, or they end up there too.

`virga centrals setup` run again changes nothing on a cluster whose OVN works. It leaves a central that has the members' series as it runs, and restarts no member's `ovn-controller`. Once an update has brought the members a new series, it installs that in one central after the other, and touches the next only when the databases of the last are up.

The `ovn` module looks after OVN in Virga's own operations:

- **A power-off,** `virga cluster poweroff` or `virga env stop`, refuses while a central is down, before it stops anything. It stops the apps and leaves the centrals running until their members go off. The members after the first can take half a minute each, since the databases take no change once two centrals are gone and Incus waits for one.
- **A power-on,** `virga cluster poweron` or `virga env start`, waits for the databases, for every member to be connected and for the networks, and starts the apps after that. The networks take up to a minute: Incus starts them before any central runs, and tries again every minute. An app that you start by hand before that reaches the other apps and nothing outside, and even that only once a central has accepted its member's connection. Until then Incus refuses to start it.
- **A reboot,** `virga incusos reboot <member>`, refuses while a central is down too, since the databases need the other two once the member goes. The member's central stops and starts with it. Its instance has `cluster.evacuate=stop` in `main.tf`, so it stays on its member. An update, `virga incusos update`, does the same for each member in turn.

`virga ovn raft`, `virga ovn chassis` and `virga ovn networks` say how the databases, the members' connections and the networks stand.

One thing is right for a test and wrong for a real cluster: **the databases take connections without TLS,** `--db-nb-create-insecure-remote=yes` in `install.sh` and `tcp:` in `main.tf`. Anything on the members' network can read and change every OVN network. A real cluster's belong on `ssl:`, with a certificate for each central, for the members' OVN service and for Incus, `network.ovn.ca_cert`, `network.ovn.client_cert` and `network.ovn.client_key`.

## On a real cluster

`virga centrals setup` is refused on a real cluster, since Virga applies tofu code to an environment alone. There you take its four steps by hand, once every member has joined.

**Which OVN to install** depends on the members. `ovn-northd` in the centrals must not be newer than `ovn-controller` on any member, so take the series of the oldest release a member runs. The release's manifest has it as the version of `ovn-host`:

```sh
release=202612240411
curl -s https://images.linuxcontainers.org/os/$release/x86_64/IncusOS_$release.manifest.json.gz | gunzip | jq -r '.packages[] | select(.name == "ovn-host").version'
```

For 202612240411 it prints `1:26.09.0-amd64-debian13-202609211807`, so the series is `26.09`. `install.sh` pins it in the instance, so an `apt upgrade` there brings fixes and no later series.

1. Make the centrals' instances:

   ```sh
   tofu apply -target=incus_instance.ovn_central
   ```

2. Install OVN in one central after the other, from the first on. The arguments are the series, the central's own address, the address of a central to join, then both databases. Only the first of a new cluster gets `""` for the central to join, and creates the databases:

   ```sh
   nb=tcp:192.0.2.101:6641,tcp:192.0.2.102:6641,tcp:192.0.2.103:6641
   sb=tcp:192.0.2.101:6642,tcp:192.0.2.102:6642,tcp:192.0.2.103:6642
   incus exec <remote>:ovn-central-1 -- sh -c "$(cat virga/centrals/install.sh)" install.sh 26.09 192.0.2.101 "" $nb $sb
   incus exec <remote>:ovn-central-2 -- sh -c "$(cat virga/centrals/install.sh)" install.sh 26.09 192.0.2.102 192.0.2.101 $nb $sb
   incus exec <remote>:ovn-central-3 -- sh -c "$(cat virga/centrals/install.sh)" install.sh 26.09 192.0.2.103 192.0.2.101 $nb $sb
   ```

3. Switch on the OVN service of each member. This is a `PUT` of `/1.0/services/ovn` on the member's IncusOS API, which replaces all of the service's settings:

   ```sh
   echo "{config: {enabled: true, database: \"$sb\"}}" | incus admin os service edit <remote>:ovn --target node-1
   ```

4. Apply the whole root:

   ```sh
   tofu apply
   ```

**When you update the cluster,** update the members first, which `virga incusos update` does, and the centrals after, once every member runs the new release. Run `install.sh` again with the new series in one central after the other. The databases exist now, so every central gets the address of another one to join, the first too. The script ends once the central's databases are up, so wait for it before you go on to the next.

## Your own copy

To start a repository of your own from a copy of this directory, run these two commands in the copy's `virga/`, since the example's `virga/go.mod` points at the checkout it sits in and a copy takes Virga as any Go module:

```sh
go mod edit -dropreplace hosaka.cc/virga
go get hosaka.cc/virga@latest
```

Then run `git init` at the top of the copy, since Virga stages only what git lists. Nothing needs committing.

The values in `environment.auto.tfvars` are made up. Put your own cluster's there. The centrals' addresses and `ovn_range` are on the members' network, and nothing else may have them, a DHCP server's range included. Copy `secrets.auto.tfvars.example` to `secrets.auto.tfvars` and put the real token in that file, which git ignores and Virga never opens. A test writes a made-up one.

**Take a member out of `members` only once it has left the cluster.** Each has an entry of its own in the state, `incus_network.uplink_member`, and the provider's delete of one deletes the whole network `uplink`, on every member. Incus refuses that only while something uses the network. Once the member has left, the next apply finds its entry gone and has nothing to delete. An `incus_server` with a `target` has no such way: once its member has left, its refresh fails with `Cluster member not found`, and so does each apply of the whole root, until `tofu state rm` takes the entry out. The one in `main.tf` has no `target`.

`.terraform.lock.hcl` pins the provider `lxc/incus` at 1.2.1, which replaces the instance on a placement edit, so its disk starts empty. Later releases will move it in place.
