# cluster-basic

A complete small repository on the reference topology, three IncusOS nodes. Its OpenTofu root puts one container on the cluster, on the network its members share, and `virga/` tests that root on a virtual copy of the cluster.

The files of the root are of three kinds:

| Kind | File | In a test |
|---|---|---|
| structure | `versions.tf`, `backend.tf`, `variables.tf`, `main.tf` | copied as they are |
| placement | `placement.auto.tfvars` | copied, and edited by a scenario the way an operator edits it |
| environment | `environment.auto.tfvars` | never copied, written from the virtual machines' facts |

`virga/seam.go` names the last two, and `virga/topology.yaml` describes the machines.

Two commands run its scenario:

- `virga test`, from this directory, keeps the environment and its snapshots for the next run.
- `just example cluster-basic`, from Virga's checkout, runs it on a copy of this directory.

The scenario applies the root to a new cluster, moves the app to another member by editing the placement and applies again.

To start a repository of your own from a copy of this directory, drop the `replace` line of `virga/go.mod` and require a version of Virga there. Run `git init` in the copy, since Virga stages only what git lists. Nothing needs committing.

The values in `environment.auto.tfvars` and the address in `backend.tf` are made up. Put your own cluster's there.

`.terraform.lock.hcl` pins the provider `lxc/incus` at 1.2.1, which replaces the instance on a placement edit, so its disk starts empty. Later releases will move it in place.
