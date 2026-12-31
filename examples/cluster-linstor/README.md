# cluster-linstor

A complete small repository whose cluster keeps its volumes on LINSTOR, replicated between three IncusOS nodes. Its OpenTofu root makes the LINSTOR controller and puts one container on the replicated pool, and `virga/` tests that root on a virtual copy of the cluster.

It is `examples/cluster-basic` with these added:

- **A drive for LINSTOR on every node,** and the section `linstor` in `virga/topology.yaml`. It names the Incus pool, `remote`, and the drives it is on.
- **The controller's instance** in `main.tf`, at an address of its own on the members' network, and the setting of the cluster's Incus that names it.
- **A module of the repository's own,** `virga/controller`, with one operation, `virga controller setup`. `virga cluster bootstrap` forms the cluster without LINSTOR, and this operation brings LINSTOR to it. It takes these steps, and builds the layer `platform` that every scenario starts from:
  1. It applies the controller's instance, and the network `uplink` that the instance is on.
  2. It installs `linstor-controller` in the instance with `install.sh`, at the version the members' satellites run.
  3. It applies the setting of the cluster's Incus that names the controller.
  4. It makes every member a satellite and creates the Incus pool `remote`, as `virga linstor setup` does.
  5. It applies the whole root.

  The module upgrades the controller in an OS update too, below.
- **`linstor_controller_member`** in the placement file, the member the controller runs on.

On a cluster without the controller `tofu apply` of the whole root fails, since Incus asks the controller for its version when the setting is applied. So the controller's instance comes first, then its package, then the setting. The whole root comes after LINSTOR is set up on every member, since the app's disk is on the pool `remote`.

The files of the root are of three kinds:

| Kind | File | In a test |
|---|---|---|
| structure | `versions.tf`, `variables.tf`, `main.tf` | copied as they are |
| placement | `placement.auto.tfvars` | copied, and edited by a scenario the way an operator edits it |
| environment | `environment.auto.tfvars`, `secrets.auto.tfvars` | never copied, written for the virtual machines |

`virga/seam.go` names the last two, and `virga/topology.yaml` describes the machines.

`virga test`, from this directory, runs its scenarios and keeps the environment and its snapshots for the next run. Each starts from a new cluster with LINSTOR up and the root applied:

- **`TestUpdateMovesLINSTOR`** makes the app's volume grow, updates the cluster to another release of IncusOS and reboots the controller's member. It runs when you name both releases, the one to start from and the one to update to, `UPDATE_FROM=202612192303 VIRGA_RELEASE=202612240411 virga test`, and is skipped otherwise.
- **`TestPowerOffKeepsAGrownVolume`** has Incus move the stopped app to the member without a disk of its volume, makes the volume grow and powers the cluster off and on.
- **`TestAppRunsOnLINSTOR`** moves the app to another member by editing the placement and applies again.

It needs a Linux x86_64 machine with `virga`, `go`, `git` and `tofu` on the path, KVM, swtpm and about 12 GiB of memory for the nodes, and an Incus daemon that `incus remote add virga unix://` has made the remote `virga`.

A run asks these hosts outside:

| Host | For what |
|---|---|
| `images.linuxcontainers.org` | IncusOS, and the images of the controller and the app |
| `registry.opentofu.org` and GitHub | the provider `lxc/incus` |
| `deb.debian.org` | the packages the controller's depends on |
| `packages.linbit.com` | `linstor-controller`, from LINBIT's public repository |

When Debian's mirror or LINBIT's repository can't be reached, the step `install linstor-controller <version>` fails with the last lines the script printed, which name the host it asked. The setup stops there, and `virga operation resume <id>` runs the step again. `virga test` run again builds the layer from the formed cluster. A repository that answers and lacks the version fails the same step with `packages.linbit.com has no linstor-controller <version>`, and nothing installs another version in its place, since LINSTOR refuses a satellite of another version than its controller's.

The last lines a failed install prints on stderr go into the operation's record and the run's log, in Virga's state directory on the machine that ran it. If you point `install.sh` at a repository of your own, keep credentials out of its URL, or they end up there too.

`virga cluster poweroff` and `poweron`, which `virga env stop` and `virga env start` run, look after LINSTOR:

- **A power-off refuses** while LINSTOR isn't in sync, before it stops anything. It leaves the controller running until its member goes off.
- **It reads the size of each volume with an exact size** in LINSTOR, as Incus makes them, through a container that runs on a member with a replica of it. When it says that none runs there, start any container on one of the members it names.
- **A volume that grew past its exact size loses that size for good,** before the first app stops, since the volume would shrink back otherwise. LINSTOR takes one only before a volume has a replica. Incus removes it itself when it resizes a volume.
- **A power-on starts the apps** once every satellite is online and LINSTOR is in sync.

`virga incusos update` takes LINSTOR along, since LINSTOR refuses a satellite of another version than its controller's:

- **The controller is upgraded once,** after every member has staged the release and before the first one reboots. `virga/controller` runs `install.sh` again, at the version of the satellites the members staged. Where the release brings no other version of LINSTOR, nothing is installed. The script pins `linstor-controller` and `linstor-common` to the version it installs, so an `apt upgrade` in the instance leaves both as they are.
- **An app is down for as long as its member's reboot takes** when LINSTOR's version changes. An app can't start on a member that still has the old satellite, so the apps stop with their member and start again on it. That goes for every member but the last to reboot, whose apps move to the others and back. Where the version stays, the apps of every member move.
- **The controller's member reboots last,** and the controller stops and starts with it. Its instance has `cluster.evacuate=stop` in `main.tf`, so the apps have moved by the time it stops. Without that the apps of its member would stop too.
- **A version that `packages.linbit.com` lacks** fails the step `upgrade LINSTOR's controller`, before any member has rebooted, and the old controller runs on. Run `virga operation resume <id>` once the repository has the version.
- **A controller whose instance is stopped** fails that step too, before anything is installed. The error has the command that starts it.

Before an update, `virga linstor status` says which LINSTOR version the update brings and whether the module's `UpgradeController` upgrades the controller.

A repository without this module has its controller upgraded by hand. The update stops before the first reboot and names the version. Install that where the controller runs, then run `virga operation resume <id>`.

`virga incusos reboot <member>` looks after LINSTOR the same way for one member.

Two things are right for a test and wrong for a real cluster:

- **The controller's API is plain `http` with no authentication,** `storage.linstor.controller_connection` in `main.tf`, so anything on the members' network can change the storage. A real cluster's belongs on `https`, where Virga verifies it by `storage.linstor.ca_cert` and presents `storage.linstor.client_cert`, as Incus does.
- **`linstor-client` isn't pinned to a version** in `install.sh`, so an install takes the newest one. The line for LINBIT's repository there is `http`, and apt verifies what it fetches against the key the script fetches over `https`.

To start a repository of your own from a copy of this directory, run these two commands in the copy's `virga/`, since the example's `virga/go.mod` points at the checkout it sits in and a copy takes Virga as any Go module:

```sh
go mod edit -dropreplace hosaka.cc/virga
go get hosaka.cc/virga@latest
```

Then run `git init` at the top of the copy, since Virga stages only what git lists. Nothing needs committing.

The values in `environment.auto.tfvars` are made up. Put your own cluster's there, and for the controller an address on the members' network that nothing else has. Copy `secrets.auto.tfvars.example` to `secrets.auto.tfvars` and put the real token in that file, which git ignores and Virga never opens. A test writes a made-up one.

**Take a member out of `members` only once it has left the cluster.** Each has an entry of its own in the state, `incus_network.uplink_member`, and the provider's delete of one deletes the whole network `uplink`, on every member. Incus refuses that only while something uses the network. Once the member has left, the next apply finds its entry gone and has nothing to delete. An `incus_server` with a `target` has no such way: once its member has left, its refresh fails with `Cluster member not found`, and so does each apply of the whole root, until `tofu state rm` takes the entry out. The one in `main.tf` has no `target`.

`.terraform.lock.hcl` pins the provider `lxc/incus` at 1.2.1, which replaces the instance on a placement edit, so the app's disk starts empty. Later releases will move it in place. The controller is an instance like any other there, and it keeps its database on its disk, so leave `linstor_controller_member` as it is once the cluster holds volumes.

## On a real cluster

`virga controller setup` is refused on a real cluster, since Virga applies tofu code to an environment alone. There you take its steps by hand, once the nodes run IncusOS and `virga/topology.yaml` has their addresses and the ids of their drives. `<remote>` is the name of the cluster's Incus remote, which the first step adds. First read the two things above that are right for a test and wrong for a real cluster. Step 4 applies one of them, the controller's plain `http` address.

1. Form the cluster with every node:

   ```sh
   virga cluster bootstrap --cluster <remote>
   ```

2. Make the controller's instance. This makes the network `uplink` on every member too, since the instance is on it:

   ```sh
   tofu apply -target=incus_instance.linstor_controller
   ```

3. Install the controller in its instance. It must have the version of the members' satellites, so ask Virga for that version first:

   ```sh
   virga linstor setup --cluster <remote> --dry-run
   ```

   The command changes nothing. It is refused, because Incus has no address of a controller yet, and the refusal names the version: `Set it to the address of a controller of version 1.35.3`. Leave the setting to the next step, and give the version to `install.sh`:

   ```sh
   incus exec <remote>:linstor-controller -- sh -c "$(cat virga/controller/install.sh)" install.sh 1.35.3
   ```

4. Give Incus the controller's address:

   ```sh
   tofu apply -target=incus_server.linstor
   ```

5. Set LINSTOR up on every member, which creates the Incus pool `remote` too:

   ```sh
   virga linstor setup --cluster <remote>
   ```

6. Apply the whole root:

   ```sh
   tofu apply
   ```
