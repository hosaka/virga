# cluster-basic

A complete small repository on the reference topology, three IncusOS nodes. Its OpenTofu root puts one container on the cluster, on the network its members share, and `virga/` tests that root on a virtual copy of the cluster.

The files of the root are of three kinds:

| Kind | File | In a test |
|---|---|---|
| structure | `versions.tf`, `variables.tf`, `main.tf` | copied as they are |
| placement | `placement.auto.tfvars` | copied, and edited by a scenario the way an operator edits it |
| environment | `environment.auto.tfvars`, `secrets.auto.tfvars` | never copied, written for the virtual machines |

`virga/seam.go` names the last two, and `virga/topology.yaml` describes the machines.

`virga test`, from this directory, runs its scenario and keeps the environment and its snapshots for the next run. The scenario applies the root to a new cluster, moves the app to another member by editing the placement and applies again. It needs a Linux x86_64 machine with `virga`, `go`, `git` and `tofu` on the path, KVM, swtpm and about 12 GiB of memory for the nodes, and an Incus daemon that `incus remote add virga unix://` has made the remote `virga`.

To start a repository of your own from a copy of this directory, run these two commands in the copy's `virga/`, since the example's `virga/go.mod` points at the checkout it sits in and a copy takes Virga as any Go module:

```sh
go mod edit -dropreplace hosaka.cc/virga
go get hosaka.cc/virga@latest
```

Then run `git init` at the top of the copy, since Virga stages only what git lists. Nothing needs committing.

The values in `environment.auto.tfvars` are made up. Put your own cluster's there. Copy `secrets.auto.tfvars.example` to `secrets.auto.tfvars` and put the real token in that file, which git ignores and Virga never opens. A test writes a made-up one.

**Take a member out of `members` only once it has left the cluster.** Each has an entry of its own in the state, `incus_network.uplink_member`, and the provider's delete of one deletes the whole network `uplink`, on every member. Incus refuses that only while something uses the network. Once the member has left, the next apply finds its entry gone and has nothing to delete.

`.terraform.lock.hcl` pins the provider `lxc/incus` at 1.2.1, which replaces the instance on a placement edit, so its disk starts empty. Later releases will move it in place.
