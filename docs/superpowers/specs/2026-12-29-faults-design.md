# Faults

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

A fault is something the engine does to a virtual cluster that an operator would never do on purpose. Faults take an environment and can't be given a real cluster.

| Fault | What the engine does | Depth |
|---|---|---|
| `Kill(node)` | stops the machine by force, as a power cut does, then records the node as lost. `virga env start` leaves it down, [Environments](2026-12-29-environments-design.md). | full |
| `Start(node)` | refuses a node that isn't lost. It powers a killed node on again with its disks as they were, then takes it off the list. Then it asks the nodes that aren't lost whether they are a cluster, as `virga env start` does, and ends once every member reaches the others, or once every node has answered that it isn't clustered. The two waits share 15 minutes, since the node boots first. With half of the nodes or more lost it ends at once, [Environments](2026-12-29-environments-design.md). It is the case "a node that answers again isn't lost". | full |
| `Reinstall(node)` | installs the node again, [Installing IncusOS](2026-12-29-installing-incusos-design.md): its system from its `empty` snapshot, its data drives kept as they are, on the release the other nodes run, below. Then it takes the node off the list. It is how a lost node is rebuilt, and how a rebuilt node meets its old pool. `virga env reinstall` runs it, under the environment's lock. | full |

A node the topology lacks is an error of each fault. The lost nodes are the project's `user.virga.lost`, and `virga env show` lists them. A restore removes the list, in the same project update that records the restore, since every machine comes back from the layer's snapshot. No layer holds a lost node, because none is taken while a node is lost, [Layers and the cache](2026-12-29-layers-design.md).

A reinstall installs the release the environment's other nodes run, so a node rebuilt after an update is on the release of the cluster it joins again.

- **It asks each other node** that isn't lost and whose machine runs for its release, through the IncusOS API. A node that is lost, whose machine doesn't run, or that runs and doesn't answer has no say, and the install's log names one that didn't answer.
- **Their release becomes the environment's,** `user.virga.release`, before the install starts, so an install that fails leaves the new record.
- **While they run more than one release it refuses** with exit code 2 and nothing changed: `<node> runs <release> and <node> runs <release>, finish the update before a reinstall`.
- **With no other node that answers** it installs the release the environment is recorded at, also when every other machine runs and none answers.

A node killed seconds after a write loses what was still in its page cache. A test that checks data after a fault syncs first, which the probe does for it, [The harness](2026-12-29-harness-design.md).
