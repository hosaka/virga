# The module interface

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then, of [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed) and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

A module is a Go package: the part of the model it observes, its checks, the operations it owns and its part in other modules' operations. Virga's own modules use this interface and nothing else.

## What a module implements

Every module implements `module.Module`, which has two methods:

```go
// package module
type Module interface {
	Name() string
	Reads() []string
}
```

`Name` is the key of the module's part in the model, the word after `virga` in its commands and the key of its section in a topology. `Reads` names the modules whose parts this one reads. Everything else is in optional interfaces, and Virga finds on a module the ones it implements:

| Interface | What it brings |
|---|---|
| `module.Observer` | a part of the model. `Observe` reads it from the cluster, and `DecodePart` reads it back from a saved model, [The model and checks](2026-12-29-model-and-checks-design.md). |
| `module.Checker` | the module's checks, `Checks` |
| `module.Diagnoser` | what the module finds out about a node when a wait runs out of time |
| `module.StatusColumns` | columns in the table of `virga status` |
| `module.StatusOwner` | a status of its own, the command `virga <module> status`, below |
| `module.Differ` | lines for the differences between the topology and the cluster that fail no check, below |
| `module.ExecDescriber` | which commands `Observe` runs in instances, for the help |
| `module.Seeder` | what the module adds to a node's seeds, [Installing IncusOS](2026-12-29-installing-incusos-design.md) |
| `op.Owner`, `op.LocalOwner` | the module's operations and its local commands, below |
| `op.Through` | which modules answer a hook that the module's own part in an operation has, below |
| `op.Power` | the power-off and the power-on that `virga env stop` and `virga env start` run, [cluster](2026-12-29-module-cluster-design.md) |
| `seam.User` | that the module's steps work on the staged copy, [Working with your HCL](2026-12-29-seam-design.md) |
| the hooks of an operation | the module's part in it, below |

- **`Observe` and `DecodePart` are one interface,** so a module can't have one without the other.
- **A module that isn't an observer has no part in the model,** and a saved model has no key for it. The modules `virga/controller` of `examples/cluster-linstor` and `virga/centrals` of `examples/cluster-ovn` are such modules.
- **The read of a saved model passes over a part of a loaded module that isn't an observer,** as a record of an earlier version of Virga can have one. It refuses a part of a module that isn't loaded.
- **A resume needs the part of each loaded module that is an observer,** and refuses a record without one, [Operations](2026-12-29-operations-design.md). It asks for no part of any other module.
- **An assertion line for each interface,** `var _ module.Observer = Module{}` for one, makes the compiler reject a method with a wrong signature. Without the line such a method compiles, and Virga takes the module for one that doesn't implement the interface. The doc comment of each optional interface of the package `module` shows its line.

## Declaring an operation

An operation is a value in its module's package, made from a spec and typed by its arguments:

```go
// package cluster
type RemoveArgs struct {
	Member string `arg:"member" help:"The member to remove"`
}

var Remove = op.New(op.Spec[RemoveArgs]{
	Name:    "remove", // virga cluster remove <member>
	Summary: "Remove a member that's lost for good",
	Plan:    planRemove, // func(*plan.Plan, *model.Cluster, RemoveArgs)
})
```

The arguments struct is the one definition of what the operation takes:

| Use | What the engine does with the struct |
|---|---|
| the CLI | derives the positional arguments, the flags and their help from its tags |
| a test | `cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})` is the intent a scenario asks for |
| an external command | gets it as JSON on stdin |
| the operation record | stores it as JSON |

- **Every exported field is an argument,** a positional with `arg:"<name>"` or a flag with `flag:"<name>"`, and `help:"..."` is its help. Positionals keep the order of the fields.
- **An argument is** a `string`, a `bool`, an `int`, a `[]string`, or a type that parses from text and writes itself as text. A `[]string` takes more than one value, and only the last positional can be one. A `bool` is never a positional, and no flag takes the name of one the engine adds. `op.New` panics on a struct it can't use, so the first test of the module finds it.
- A module never imports the CLI framework. `--dry-run`, `--yes`, `--detach`, the help layout and the exit codes come from the engine for every operation.
- The spec carries the summary, the description and the examples that the command's help prints.
- **The spec's `Observe`** reads what this operation alone needs into its module's part of the model, [Operations](2026-12-29-operations-design.md). The update reads the provider's offer in it.
- **The spec's `Forms`** says that the operation forms its cluster, so `--cluster` may name a remote the Incus client doesn't have yet, [Real clusters](2026-12-29-real-clusters-design.md).
- **A module that owns operations** implements `op.Owner`, whose `Operations` lists them, and each becomes a command under the module's name, [Command line interface](2026-12-29-cli-design.md).

An operation is carried out by a plan or by an external command. A spec has `Plan`, or `Command` with the path of a tool and `Posts`, a function of the arguments that gives its postconditions, since it has no plan to carry them. `op.New` panics on a spec with both `Plan` and `Command`, with neither, or with `Posts` and no `Command`. One without `Posts` is carried out and then fails, since nothing checks it, [Operations](2026-12-29-operations-design.md). A script kept for now is then an operation like any other, with a name, help and postconditions, on a real cluster as well as in a test. The CLI carries it out by its command, [Operations](2026-12-29-operations-design.md), and its help gives a command's exit codes. A definition's `Command()` is `""` for an operation its plan carries out. [The adapter](2026-12-29-adapter-design.md) has the contract an external command follows.

## Taking part in another module's operation

The module that owns an operation exports one hook interface per operation, in its own package. A module takes part by implementing it, and the owner's plan calls every loaded module that does:

```go
// package cluster
type Remover interface {
	RemoveMember(p *plan.Plan, c *model.Cluster, a RemoveArgs)
}

// package linstor
var _ cluster.Remover = Module{}

func (Module) RemoveMember(p *plan.Plan, c *model.Cluster, a cluster.RemoveArgs) {
	if From(c).Settings == nil {
		return // the topology has no linstor section
	}
	// p.Gate(...), p.Step(...), p.Post(...)
}
```

- A hook adds gates, steps, waits and postconditions to the plan it's given. It changes nothing itself.
- A hook takes the operation's arguments struct, so a new argument doesn't break the modules that take part.
- **A removal's part goes by the topology or the cluster's settings,** and not by what the lost member ran. Its steps are always planned, and one is done when nothing of the member is left.
- **The spec's `TakesPart`** says whether a module implements one of the operation's hooks, and the operation's help names each loaded module for which it does.
- **A part can have hooks of its own.** linstor's part in the update calls the modules that implement `linstor.ControllerUpgrader`, [linstor](2026-12-29-module-linstor-design.md). A module whose part has a hook implements `op.Through`, whose `TakesPartThrough(d op.Definition, m module.Module) bool` says whether `m` answers a hook its part in `d` has. A module that answers takes part in the operation like one that implements the owner's hook, and so does one that answers a hook of its own part: the help names it, its code and its section are in the layer's key, [Layers and the cache](2026-12-29-layers-design.md), and the repository is checked for it when it works on the staged copy, [Working with your HCL](2026-12-29-seam-design.md).
- An operation with more than one moment has one method per moment. The power-off has one while every app still runs and one once they have stopped. The OS update has one before anything is staged, one before a member's check and one before the first reboot, and it asks one which members need a reboot although they run the target. The reboot has one before a member's reboot, one after it and one after the member's restore, which the update's roll calls for each member, and one that a member's evacuation asks as it begins. The join has one before the join, one after, and one for what the join answers about the member, [cluster](2026-12-29-module-cluster-design.md). Bootstrap and join have two more, one for the drives a module's pools are on and one that refuses a `--wipe` for a drive that another command erases, [cluster](2026-12-29-module-cluster-design.md) too.
- Every module that implements a hook carries the `var _` line, so the compiler rejects a method whose name or signature drifted.

The cluster module's remove knows nothing of LINSTOR or OVN. A cluster on plain ZFS loads incusos and cluster only, and its remove is the cluster module's entries alone.

## A local command

A module can have a command that reaches no cluster and has no plan, as `virga incusos media` is. The module implements `op.LocalOwner`, whose `Locals` lists its commands, each an `op.Local` with a name, its help, its arguments and the function that runs it.

- The function gets the topology with each node's `hardware`, [The topology](2026-12-29-topology-design.md), the release store, the loaded modules' part in a node's seeds, [Installing IncusOS](2026-12-29-installing-incusos-design.md), the certificate the Incus client presents to a remote and the command's stdout.
- The command takes no `--cluster` and no `--env`, and prints plain text whatever `--format` says.
- An error that wraps `op.ErrRefused` ends it with exit code 2, any other with 1.
- An operation, a check and a local command of one module can't share a name.

## A status

A module can have a status, the command `virga <module> status`. It shows more about the module's part of the cluster than `virga status` does, and it changes nothing, [Command line interface](2026-12-29-cli-design.md). The module implements `module.StatusOwner`:

```go
// package module
type StatusOwner interface {
	Status() Status
}

type Status struct {
	Description string
	Columns     []Column
	Lines       func(c *model.Cluster, loaded []Module) []Line
	Observe     func(ctx context.Context, t *Target, c *model.Cluster) error
}

type Line struct {
	Label, Text string
}
```

The module declares what the status shows, and Virga draws it in every format.

- **`Columns` are the columns of the table after `NODE`,** which Virga adds as the first column. The rows are the nodes of the model by name, as in `virga status`. A status without columns has no table.
- **`Lines` gives the lines under the table,** in the order that the status shows them. A label can repeat. `loaded` are the modules that Virga loaded, in the order in which it observes them, so a line can say what another module does. The columns get the model alone. Each line is one line of text, and Virga doesn't wrap it. If `Lines` is nil, the status has no lines.
- **`Observe` reads what the status needs beyond the observation,** into the model, and changes nothing on the cluster. It has the meaning of the `Observe` of an operation's spec: Virga calls it once, on the model that it observed, before it asks the columns and the lines. A read that fails puts its reason into the model, and a line shows it. If the status can't go on at all, `Observe` returns an error.
- **`Description` is the text that the command's help starts with.** A status with an `Observe` says there which requests that read sends and to whom, because the help of the other commands that read the cluster promises requests to the cluster alone.
- **`StatusColumns` is for `virga status` alone.** A module can have it, a status, or both, and the two lists of columns are independent.
- **`status` is then a name that the module can't give anything else.** If a module with a status has an operation, a check or a local command of that name, Virga refuses to start.

`module.ReportOf` turns a module with a status, a model and the loaded modules into the header, the rows and the lines. If the module is also a `module.Differ`, its differences are the last lines. The command and [the harness](2026-12-29-harness-design.md) both draw from it.

## Differences from the topology

A module compares its part of the topology with the cluster. A difference that makes Virga act wrongly on the cluster fails one of the module's checks, `cluster.described` for one. Some differences matter only for a new volume or a new copy of the cluster, so they fail nothing. For these the module implements `module.Differ`:

```go
// package module
type Differ interface {
	Differences(c *model.Cluster) []Line
}
```

`Line` is the type that a status has. `Differences` returns one line for each difference, and nil when there is none.

- **`virga status` shows the lines of every loaded module** under the checks, in the order of the modules, [Command line interface](2026-12-29-cli-design.md#flags). `module.DifferencesOf` collects them, for the command and for [the harness](2026-12-29-harness-design.md).
- **`virga <module> status` shows the lines of its own module,** after its other lines.
- **A line changes no exit code,** and no gate and no wait looks at it.
- **A module gives no line about a value that Virga didn't read,** and none when the model has no topology.
- **The label is `differs` for Virga's own modules.** A module of a repository can pick another.
