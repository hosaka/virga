# Working with your HCL

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

Your infrastructure code isn't instrumented, it's fed. Every input to tofu is one of three kinds, and each kind has exactly one way into a test:

| Kind | What it is | Into the test |
|---|---|---|
| structure | modules and the root's wiring | copied as is into the staged copy. A test never edits it. |
| placement | which member runs what | edited as data in the staged copy |
| environment | drives, MACs, addresses, seeds, outside endpoints, secrets | written each run from the virtual machines' facts. Your real environment files are never copied. |

tofu then runs on the staged copy, with a state backend of Virga's in place of the one your root names, [tofu](2026-12-29-module-tofu-design.md).

- **Your repository** is the directory that holds `virga/`, not the git checkout's top. For the binary that is the parent of `VIRGA_DIR`. For a test it is the parent of the directory of the `go.mod` at or above its working directory. An example inside Virga's checkout is therefore a repository of its own.
- **The staged copy** is built from what git would commit: tracked files and untracked ones that aren't ignored, with uncommitted changes as they are.
- **Virga takes the repository's files from git's list,** and reads one that git doesn't list only when the adapter's own code names it. There are two such cases, and outside them Virga never opens, copies, hashes or prints a file git ignores:
  - **The source and embedded files of the adapter's packages,** and of the local packages they import. A layer's key has to cover every file its code is built from, so it hashes the ones the build takes, ignored or not, with one hash per package over all of them. [Layers and the cache](2026-12-29-layers-design.md) says which packages. The `go.mod` and `go.sum` of the main modules are read too, and not hashed. An embedded file is also inside the binary. An embedded topology is one, and where its `hardware` has to hold a secret, [What Virga reads and writes](2026-12-29-files-design.md) says who can read the build.
  - **The file an operation's spec names as its command,** [Layers and the cache](2026-12-29-layers-design.md). A layer's key keeps its hash on its own, as `command <path>`, with the path as the spec writes it.

  A secret belongs in neither, and least in a command file, whose hash is kept by itself.
- **The list is git's,** `git ls-files` run in the repository for the tracked files and, with `--others --exclude-standard`, for the untracked ones. Git reads your own configuration for it, `core.excludesFile` and what `GIT_CONFIG_GLOBAL` names included. The variables that would point it at another checkout, as `GIT_DIR` does inside a hook, are dropped. So is configuration given in `GIT_CONFIG_COUNT` or by `git -c`, so a file that only a rule from there ignores is listed and staged. Every variable whose name starts with `GIT_TRACE` is dropped as well, since a trace on stderr would read as a warning. A tracked file that is deleted in the working tree is left out. The adapter's directory is left out too, so an edit to a scenario doesn't change the copy.
- **A directory that isn't in a git checkout is refused:** `<dir> isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing`. No fallback copies the tree, since without git's ignore rules a secret can't be told from a source file. A missing `git` command is refused the same way and named.
- **A list git isn't sure of is refused,** with git's own words when it warned. Under a `.gitignore` that can't be read, git lists the secrets it was told to ignore. An empty list is refused too, since a checkout above may ignore the directory.
- **What git lists and Virga can't stage is refused and named:** a submodule or a nested repository, a symbolic link that is absolute, leaves the repository or has `..` after a name, which could leave it through another link, and anything that is neither a regular file nor a link. A link inside the repository is copied as a link. A `git init` in a directory whose files your repository tracks makes no nested repository to git, and its files are staged as yours.
- **Environment files** are named in the seam manifest, below. Each is left out of the copy unread, and written there from the facts under the same path. A path git doesn't list, an ignored one for one, is written all the same. `examples/cluster-basic` has one of each: `environment.auto.tfvars`, which git lists, and `secrets.auto.tfvars`, which its `.gitignore` ignores. Virga never opens the real secrets file, and a test writes its own with a made-up token.
- **A forgotten file is an error** and not a file from production. It is a listed file in the root that tofu loads as values and the manifest doesn't name: `terraform.tfvars`, `terraform.tfvars.json`, `*.auto.tfvars` and `*.auto.tfvars.json`. The refusal is `<path> holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it`.
- **The repository is checked before anything changes,** in two places: when a layer's key takes the staged copy, [Layers and the cache](2026-12-29-layers-design.md), and in an operation in which a module that works on the staged copy takes part. There it is checked once the gates have passed, before the plan is listed, confirmed and recorded, and in a dry run and a resume as in a first run. The check is no gate and no entry of the plan. An operation that a command or a person carries out isn't checked, since its plan's steps don't run, [Operations](2026-12-29-operations-design.md).
- **The check is git's list and the manifest's check of it,** and it copies nothing. It refuses what the points above refuse, and a manifest that doesn't fit the list, below.
- **Git has 30 seconds to list the repository,** for a key, for the check and for a staging. A repository whose listing takes longer can't be staged: `listing <repo> with git took over 30s`.
- **Its refusal ends the operation, or a layer's build or a prune,** with exit code 2 and nothing changed. Inside a layer's build that has changed the environment already it exits 1, as a gate's refusal does there, [Command line interface](2026-12-29-cli-design.md). `virga env snapshot list` isn't refused and shows the layer as stale with the refusal's text, and a restore with `--reuse-stale` goes on, [Layers and the cache](2026-12-29-layers-design.md). A step stages the repository as it is by then, and fails with exit code 1, as any step does, when it no longer passes the check. In a layer's build it fails too when the files it copied aren't the ones in the layer's key, [Layers and the cache](2026-12-29-layers-design.md).
- **Git runs for the staged copy alone.** A setup without a seam manifest never runs it, and neither does an operation in which no such module takes part. So `virga env create --layer clustered` works outside a checkout where bootstrap applies none of your code, and `--layer platform` is refused there when a tofu apply builds `platform`.
- **Placement is one file** of top-level attributes whose values are member names. A scenario changes it the way an operator does, with `c.Placement(t, fn)`, [The harness](2026-12-29-harness-design.md), which sets attributes through `hclwrite`. Edits last for the test's run and are applied at every staging. Literals spread over resource blocks aren't edited.
- **Every staging is fresh.** A step that works on the copy asks for the workspace, and Virga lists, checks and stages your repository again into the run's `workspace/copy` and writes the environment anew. It empties that directory first, so it refuses one that holds a `.git`, which is a checkout and no copy. `workspace/scratch` survives the run's stagings and holds what a tool keeps for itself, tofu's data and state file for two.
- **Only an operation with a module that implements `seam.User` gets a workspace,** as its owner or as one that takes part. In any other the step that asks fails before anything is staged, and the error names the operation and its modules.
- **tofu runs on the copy as [tofu](2026-12-29-module-tofu-design.md) says.** It is refused on a real cluster, gets an environment that names no cluster of yours and keeps its state with the environment, so a restored layer brings back the state that matches its machines. An override file swaps the backend without touching your files, and nothing else is overridden: your provider block takes the remote's name and address from inputs, as the contract below asks.
- **There are no `var.is_test` switches.** A configuration that branches on being tested isn't the one being tested. The contract is that your code reads everything environment-specific from inputs.
- **The root is the real root.** Most bugs are in its wiring, so a test-only root that calls your modules would skip exactly them.

Your code can take part in an operation. In a configuration where tofu creates the LINSTOR controller, the controller comes into being in the middle of bootstrap: linstor's bootstrap part has a hook for it, `linstor.ControllerHost`, [linstor](2026-12-29-module-linstor-design.md), and your module answers by applying that part of your code to the staged copy. `examples/cluster-linstor` has such a module, `virga/controller`, whose entries are these:

1. `the controller's placement names the founder`: the placement file has to put the controller on the founder, the only member there is at that point. The step fails otherwise, with both ways out: change the file, or bootstrap new nodes with `--founder`.
2. `tofu apply -target=incus_instance.linstor_controller`, the instance and what it depends on.
3. `install linstor-controller <version>`: a script run in the instance through Incus's exec API, which installs the package at the satellites' version. The step has 10 minutes, and a failure carries the last 20 lines of the script's stderr.
4. `tofu apply -target=incus_server.linstor`, which sets `storage.linstor.controller_connection`.

The module implements `seam.User`, so the repository is checked before the bootstrap and the staged copy is in the key of `clustered`, [Layers and the cache](2026-12-29-layers-design.md). It takes part in the OS update too, where it runs the script again, [linstor](2026-12-29-module-linstor-design.md).

Where this ends up is placement as data: every node name in the root moves into one placement file that operators, operations and tests edit alike. tofu is only the first workspace. The engine can feed any tool that takes files and runs commands the same way.

## The seam manifest

The seam manifest names the files of the root that aren't structure, and the providers the root may need. The adapter's setup has it as `Seam`. This is the one of `examples/cluster-basic`:

```go
// virga/seam.go
var seamManifest = seam.Manifest{
	Placement: "placement.auto.tfvars",
	Providers: []string{"lxc/incus"},
	Environment: []seam.File{
		{Path: "environment.auto.tfvars", Write: environment},
		{Path: "secrets.auto.tfvars", Write: secrets},
	},
}
```

| Field | What it holds |
|---|---|
| `Root` | where tofu runs, relative to the repository, empty for its top |
| `Placement` | the placement file, relative to the root, empty for none. Git has to list it. |
| `Environment` | each environment file, its `Path` relative to the root and its `Write`, the function that writes it from the facts |
| `Providers` | the source of each provider that the root and its modules may need, as `required_providers` writes it. A root that needs another is refused before anything is applied, [tofu](2026-12-29-module-tofu-design.md). One the root doesn't need is no error. |

What `virga init` writes has no seam, so a repository adds three things to the setup in its `virga/main.go`: `tofu.Module{}` among the modules, [tofu](2026-12-29-module-tofu-design.md), a `platform` layer built by `tofu.Apply` among the layers, [Layers and the cache](2026-12-29-layers-design.md), and the manifest as `Seam: &seamManifest`. `examples/cluster-basic/virga/main.go` has all three, and `cluster_test.go` beside it is a scenario that starts from `platform`.

A module whose steps work on the staged copy implements `seam.User`, as the tofu module does. A setup that has such a module and no manifest refuses to start with exit code 2, and so does one whose manifest names a path outside the repository, a path twice, a file with no `Write` or a provider that isn't written as a source.

The manifest names real paths, and the check of the repository, above, holds it against git's list. It refuses a root that git lists no file under, a path that goes through a link git lists, an environment file that is a link or a directory, and a placement file that is a link or that git doesn't list.

## The facts

The facts are what an environment's machines have. An environment file's `Write` gets them at every staging:

```go
type Facts struct {
	Name    string       // the environment's, and its cluster's remote in the client configuration
	Address string       // where the cluster's API answers, "https://10.71.3.11:8443"
	Domain  string
	Subnet  netip.Prefix
	Gateway netip.Addr
	Release string
	Nodes   []Node // in topology order
}

type Node struct {
	Name    string
	Address netip.Addr
	MAC     string
	Drives  map[string]string // the topology's drive name to its /dev/disk/by-id path
}
```

`seam.Values` makes a tfvars file of a map, its attributes sorted by name. `examples/cluster-basic` writes both its environment files with it:

```go
// virga/seam.go
func environment(f seam.Facts) ([]byte, error) {
	members := make([]string, len(f.Nodes))
	for i, n := range f.Nodes {
		members[i] = n.Name
	}

	return seam.Values(map[string]any{
		"cluster": map[string]string{"remote": f.Name, "address": f.Address},
		"members": members,
	})
}

func secrets(seam.Facts) ([]byte, error) {
	return seam.Values(map[string]any{"app_token": "made-up-for-the-test"})
}
```
