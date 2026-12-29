# The module interface

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

A module is a Go package: the part of the model it observes, its checks, the operations it owns and its part in other modules' operations. Virga's own modules use this interface and nothing else.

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
- **A part can have hooks of its own.** linstor's part in bootstrap calls the modules that implement `linstor.ControllerHost`, and its part in the update those that implement `linstor.ControllerUpgrader`, [linstor](2026-12-29-module-linstor-design.md). A module whose part has a hook implements `op.Through`, whose `TakesPartThrough(d op.Definition, m module.Module) bool` says whether `m` answers a hook its part in `d` has. A module that answers takes part in the operation like one that implements the owner's hook, and so does one that answers a hook of its own part: the help names it, its code and its section are in the layer's key, [Layers and the cache](2026-12-29-layers-design.md), and the repository is checked for it when it works on the staged copy, [Working with your HCL](2026-12-29-seam-design.md).
- An operation with more than one moment has one method per moment. The power-off has one while every app still runs and one once they have stopped. The OS update has one before anything is staged, one before a member's check and one before the first reboot, and it asks one which members need a reboot although they run the target. The reboot has one before a member's reboot, one after it and one after the member's restore, which the update's roll calls for each member, and one that a member's evacuation asks as it begins. The join has one before the join, one after, and one for what the join answers about the member, [cluster](2026-12-29-module-cluster-design.md). Bootstrap and join have one more, for the drives a module's pools are on, [cluster](2026-12-29-module-cluster-design.md) too.
- Every module that implements a hook carries the `var _` line, so the compiler rejects a method whose name or signature drifted.

The cluster module's remove knows nothing of LINSTOR or OVN. A cluster on plain ZFS loads incusos and cluster only, and its remove is the cluster module's entries alone.

## A local command

A module can have a command that reaches no cluster and has no plan, as `virga incusos media` is. The module implements `op.LocalOwner`, whose `Locals` lists its commands, each an `op.Local` with a name, its help, its arguments and the function that runs it.

- The function gets the topology with each node's `hardware`, [The topology](2026-12-29-topology-design.md), the release store, the loaded modules' part in a node's seeds, [Installing IncusOS](2026-12-29-installing-incusos-design.md), the certificate the Incus client presents to a remote and the command's stdout.
- The command takes no `--cluster` and no `--env`, and prints plain text whatever `--format` says.
- An error that wraps `op.ErrRefused` ends it with exit code 2, any other with 1.
- An operation, a check and a local command of one module can't share a name.
