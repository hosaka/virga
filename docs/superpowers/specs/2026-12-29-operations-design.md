# Operations

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed).

An operation observes the cluster into a model, decides a plan from it, and only then acts. The same code runs on a real cluster and on a virtual one. An operation that needs a read no other run needs, as the update does with the provider's offer, does it once per run, a resume's included: after the first observation, into that same model, and before the plan and its gates. Only a gate that observes again, below, has it read again, into the new model.

## The plan

A plan is built by the operation's owner and by every loaded module that takes part in it. It has four kinds of entry:

| Entry | What it is | When it runs |
|---|---|---|
| gate | a named condition on the model that must hold for the operation to be safe | all of them, before any step |
| step | one change: what it says, how to do it, and how to tell it's done | in plan order |
| wait | a check that must hold within a deadline | in plan order, before the entry after it |
| postcondition | a check that says the operation worked | all of them, after the last step, within a deadline |

Every gate from every module is evaluated before anything changes, and all the failures are reported together. An operation with a failed gate is refused: nothing changed, exit code 2. Its error reads `refused, nothing changed:` and then every failed gate with its reason. Once the gates have passed, an operation that works on your repository checks it too, [Working with your HCL](2026-12-29-seam-design.md).

A gate that can't be judged for a reason that another gate of the plan reports marks its failure with that gate's name, `model.Unjudged`. Several gates need what one server says, and while it doesn't answer its reason is given once. Such a gate is `not judged, it waits on the gate <name>`, in the run's lines and events and in the refusal. It never counts as passed.

- **It is not judged only while the gate it waits on is refused on the same model.** When that one holds, isn't in the plan or waits on it in turn, the gate is refused with its own reason, so nothing runs past a gate that wasn't judged.
- **When the gate it waits on waits on another,** it names the refused one at the end.
- **Outside the gates the mark says nothing.** A wait, a postcondition or a check that `virga` or a scenario asks fails with the reason itself.

A gate can say how long its condition may take to hold, `Plan.GateWithin`, for one that also fails for a moment on a cluster that is well. While every gate that is refused says so, the run observes again every 2 seconds and asks every gate on the new model. The last time is on an observation that began once the longest time of those that are refused had passed, counted from the first model. A gate that isn't judged has the time of the one it waits on, whatever its own.

- **All gates have to hold on one model.** A gate that held before and fails now is judged like any other.
- **It prints `gate <name>: waiting, <report>` once** for each gate that waits, and `not judged` once for each that waits on another. At the end comes every gate's `ok`, `refused` or `not judged` by the model that decided. A dry run waits as well.
- **It refuses at once** when a gate without such a time is refused, or when its check says that waiting won't help. A gate has no time either in a plan that can't pass on a later model, as one of linstor's made without the controller's lists, [linstor](2026-12-29-module-linstor-design.md). The error has every failed gate, as above.
- **The plan stays the one made from the first model,** which the record has and the plan's lines go by. The steps start from the newest one.
- **An observation that fails is no answer about a gate,** and neither is one without the list of the members, [The model and checks](2026-12-29-model-and-checks-design.md), so the run asks on. When the last one fails, the refusal has each failed gate's last report and then why there was no model.
- **An observation takes its own time,** [The model and checks](2026-12-29-model-and-checks-design.md), so the refusal can come minutes later than the gates' times when nothing answers.
- **A resume that finds another cluster than its record's is refused at once.** A server that gives no list of its members and proves to be of another cluster fails the observation instead, so there the refusal comes once the time has passed.

A wait is for a condition that has to be true again mid-operation. The OS update waits for replicas to be in sync before each next reboot, which a gate at the start can't promise.

A plan also says things to the person who reads it. None of them changes what runs or refuses anything:

- **A section,** `Plan.Section`, is a part of the plan that is read as one, such as one member's reboot. The entries and notes added after it are in it, a hook's too, and its title is printed above them. What comes before the first section has no title.
- **A note,** `Plan.Note`, is a line in its section that explains or warns, such as a member that boots a newer OS at its next power-on. The things it is about, such as instances, are its items and not part of its text.
- **The summary** says what is about to happen, a line each. `Plan.Summary` adds one, and `Plan.Caution` one that mustn't be missed: data that is deleted, or a run that is going to stop. The operation adds its own lines and each hook those of its part. `Plan.Carried` tells them that a command or a person carries the operation out, below, where the plan's own steps don't run. It is printed under the plan's header and once more right above the confirmation, [Logging and error reporting](2026-12-29-logging-and-errors-design.md).

Postconditions decide whether an operation worked, whoever carried it out. For a removal: the member is gone, the OVN rafts and chassis are clean, LINSTOR forgot it. The owner and every hook add their own. They are checked together, as one wait named `postconditions` with a deadline of 5 minutes, so a timeout prints the diagnosis as any wait's does.

## Order

The owner's plan function decides where its own entries go and where each hook is called. Among the modules that implement a hook, a module runs after the modules whose parts it declared it reads, and the order of the module list breaks ties. Listing modules in another order can't reorder an operation.

## Waits

A wait polls its check every 10 seconds until it holds or its deadline passes.

- **It says why it's still waiting,** printing what the check reports whenever that changes, and nothing while it stays the same.
- **A check can say that waiting won't help.** The wait then fails at once with the check's reason. A DRBD connection that went `StandAlone` never recovers by waiting.
- **A wait can carry one remedy,** a `plan.Remedy` with a name, what it says and what it does, which reports whether it fixed something. It runs when the check's report hasn't changed for a stall period, and is given the model the check failed on, or none when the last observation failed. LINSTOR's sync wait re-attaches replicas that stopped resyncing.
- **A remedy that fixed something doesn't run again.** It has its own time to work, `Settle`, or without one another stall period. If the report then stays the same for that long, the wait fails and prints the diagnosis, as a timeout does. Once the report has changed, as after a fix of only a part of what the wait waits for, the wait goes on to its deadline. A request that was sent counts as a fix whether or not its answer came back.
- **A remedy that found nothing to fix** leaves the wait running to its deadline and says so, `remedy <name> found nothing to fix`. It runs again after the next stall period without a change, since what the wait waits for may still be on its way.
- **A remedy that fails on an error the cluster answered,** as a step does below, fails the wait at once. Any other error goes to the run's log.
- **On a timeout it prints a diagnosis:** what each member sees on its own, as [Logging and error reporting](2026-12-29-logging-and-errors-design.md) describes.
- **A wait can carry a probe in place of its check,** asked every 2 seconds. Its timeout prints the diagnosis of the run's earlier model, [The model and checks](2026-12-29-model-and-checks-design.md), since the wait observed none.
- **A wait can say how to go on when it fails,** where only the operation knows it. The text follows the wait's last report, which it is made from, and comes before the two commands every unfinished operation names. It comes at the deadline, when the remedy changed nothing and when the check says that waiting won't help, so it doesn't speak of the time. A join's last wait has one and a power-on's wait on the infrastructure, [cluster](2026-12-29-module-cluster-design.md), and so do waits of an update and of a member's reboot, [incusos](2026-12-29-module-incusos-design.md), and the waits on LINSTOR of a power-off, a power-on, an update and a member's reboot, [linstor](2026-12-29-module-linstor-design.md).

## Order among members

An operation that works through the members one by one has an order of its own, and its hooks can constrain it. A hook gives constraints, `plan.Before`, each saying that one member comes before another and why, and the owner sorts the members with `plan.Order(preferred, constraints)`: at each place it takes the first member of its own preference whose predecessors are placed, so every constraint holds and the preference decides the rest. A constraint that names a member the cluster lacks is passed over. Constraints that contradict each other fail a gate that names them, each as `<first> before <then> (<why>)`. A hook that can't tell its constraints gives the reason beside those it knows. When these can hold together the same gate fails with that reason, which `model.Unjudged` can mark as another gate's to report. The update prefers the members that don't vote first, then the voters, the database leader last, each group by name, and its hook is `incusos.Orderer`, [incusos](2026-12-29-module-incusos-design.md). linstor's constraints put the members with LINSTOR storage first and the controller's member last among them, [linstor](2026-12-29-module-linstor-design.md), so there the leader isn't always the last to reboot.

## Steps

A step says how to tell it's done with its `Done`, a check of the model like any other, and the runtime asks it twice. What couldn't be read doesn't count as done. An answer that a step's probe, below, gives after the run was interrupted or the deadline passed counts for nothing.

- **Before the step,** against the live cluster. A step that is already done is skipped and shown as such.
- **After `Do` returns,** against a fresh observation at once and then every 10 seconds until the step's deadline, a minute unless the step names another. A step that never becomes done has failed, whatever `Do` returned.
- **An error the cluster answered fails the step at once,** an error status or an operation that ended in failure, and `Done` isn't asked. `Do` marks such an error with `plan.Final`, as it marks any failure that waiting can't change, a document it couldn't keep for one. An answer that waiting changes isn't final: the `Do` asks again for as long as it sees fit, as the reboot's evacuate and restore do while Incus answers that it can't reach the member yet, [incusos](2026-12-29-module-incusos-design.md). Any other error, a connection that broke or a timeout, may have lost the answer, so it goes to the run's log and `Done` decides until the deadline: a join whose request loses its connection while Incus restarts is done once the member shows up. An error that isn't marked counts as a lost answer.

A step with nothing observable, restarting a service for one, leaves `Done` out. It fails when `Do` does, and the operation's record decides whether it ran. One that is safe to run twice can set `Again`, which has no place beside a `Done`, and a resume then runs it though the record has it as done.

A step that only keeps a fact, [The model and checks](2026-12-29-model-and-checks-design.md), and changes nothing in the cluster can set `Keeps`, which has no place beside a `Done` either. A command or a person carries out the cluster's changes and can't keep a fact for Virga, so a carried run runs these steps first, [Carried out by a command or by hand](#carried-out-by-a-command-or-by-hand). That is for a fact a later operation goes by, as the power-off's list. A step that keeps one for a later step of the same plan leaves `Keeps` out, since who carries the plan out does both, as with `note what runs on <member>`, [linstor](2026-12-29-module-linstor-design.md).

A step can carry a probe, a question its `Do`'s module asks the cluster directly, a dial of one address for one. The runtime then asks the probe where it would ask `Done`, before the step and after `Do` at once and then every 2 seconds, and observes nothing for the step. `Done` still says how the step stands on the model a plan is listed from. A probe is for a step whose `Done` reads one thing that the rest of an observation would wait long for, as a member that is off makes every other read of it run into a timeout. While the runtime waits after `Do`, the probe's report goes to the run's log each time it changes, `step <name>: waiting, <report>`, and isn't printed.

## The operation record

An operation writes a record once its gates have passed and it is confirmed, before its first entry, unless a command or a person carries it out, below. The record is the directory `<state>/virga/operations/<id>/` and holds three files:

| File | What it holds |
|---|---|
| `model.json` | the model the plan was built from |
| `log.jsonl` | a line per gate, step, wait and postcondition, with the run and the outcome, and a line when a step's `Do` begins. A failed step's line has `unsent` when its `Do` said that its request changed nothing, and `answer`, the error that request was answered with, when it was refused |
| `record.json` | the operation, its cluster, the id and arguments of each run, its status and the process that holds it |

A run names the record of its first operation by its own id and each later one by a new id of the same form, as a layer's build does for its bootstrap and its power-off. A resume goes on under the record's id.

A plan is a pure function of the model and the arguments, so the record reproduces the plan exactly. `record.json` is replaced whole and the log grows a whole line at a time, so a kill leaves a record that reads, and a last line the kill cut short is ignored.

The record is what resuming works from. A plan rebuilt from the live cluster can't finish a removal: once the member is gone from Incus, nothing says which OVN raft server or chassis was its.

- **The plan's structure comes from the recorded model.** Resuming rebuilds the plan from it and walks the entries in order, asking each step's `Done`, or its probe when it has one, against the live cluster.
- **Its safety comes from the live cluster.** A gate is a function of the live model, and every gate runs again on resume. Two of the update's judge what the plan itself was decided from instead, the release the provider offered and the order among the members, [incusos](2026-12-29-module-incusos-design.md). The gates on the volumes' sizes of a power-off and of a member's reboot do so too, [linstor](2026-12-29-module-linstor-design.md), and so do the join's gates `sources of the pools outside the topology` and `networks of the cluster`, [cluster](2026-12-29-module-cluster-design.md). A gate has to pass when its subject is already gone. If the lost node answers again between the failure and the resume, the gate refuses. It has to pass on what its own operation already did too: a node that is a member of the cluster being formed passes bootstrap's gates, so a bootstrap can be resumed and run twice. Where the live model can't tell, a gate also reads which steps an earlier run of its operation began, `Plan.Began`, from the record's log: poweroff's gate passes a member that isn't `Online` once its power-off began, [cluster](2026-12-29-module-cluster-design.md). A step whose `Do` says that its request changed nothing hasn't begun. It marks the error of a request that never left with `plan.Unsent`, and of one that was answered with an error with `plan.Refused`, which keeps the answer. Both fail the step at once as `plan.Final` does, and the log has the failure as `unsent`, with its `answer`, the last of which a gate reads by `Plan.Answered`. That holds only when every start of the step, run by run, ended so. Any other start counts as begun, one without an outcome too, since its process was killed. Only the power-off's steps say so, [cluster](2026-12-29-module-cluster-design.md). Every other step that started counts as begun however it failed, a refused `reboot <member>` for one.
- **The record serves the rest of the runtime too:** `virga operation show`, `virga operation log` and `virga operation wait` read it, and `--detach` hands it to another process, below.
- **A record holds a recorded model,** so a run that failed is a test case for the decide step that planned it, on the machine that has the record.

An operation is unfinished from the moment its record is written until it ends as done or is abandoned. A failed step, a wait that timed out and a process that died all leave it unfinished, and so does a run that SIGINT, SIGTERM or SIGHUP ends, which cancels what runs. A run started with SIGHUP ignored, as `nohup` does, goes on when its terminal closes. A refused operation changed nothing and leaves nothing behind, and a run interrupted at its confirmation is refused.

While a process runs an operation, the record names it: its host, its process id, the host's boot and the process's start time. Linux gives the last two in `/proc`, macOS through `sysctl`. A process that got the same id later, after the holder ended or after a reboot, isn't the holder, and a record that names no boot and start time is held by no process of its host. The record names no process once the run ends.

A cluster has at most one unfinished operation. Starting another is refused with exit code 2, and the message names `virga operation resume <id>` and `virga operation abandon <id>`. A dry run starts nothing, so it isn't refused: a note names the unfinished operation, and the dry run writes no record and takes no lock.

- **Resuming can change flags.** `virga operation resume <id>` takes the operation's own flags, and one that is given replaces the recorded value. Positional arguments can't change. The plan is rebuilt from the recorded model and the new arguments, and the record keeps both sets. A join that failed on an old pool goes on this way with `--wipe`.
- **A resume is checked like a first run.** It observes the cluster, runs every gate of the rebuilt plan against that live model, and prints the plan with what is done and what is left. On a real cluster it asks for confirmation again, so a wipe added on resume is listed before anyone confirms it.
- **A resume is refused,** with exit code 2 and nothing changed, for an id no record has, a record that is done or abandoned, one of another cluster than its target is now, one whose operation or recorded model needs a module this binary lacks, one whose recorded model has no part of a module this binary has that observes, and one a process may still run: its holder on this host while that process lives, or a holder on another host, which this host can't tell is gone. The refusal says which.
- **Abandoning gives an operation up** and changes nothing on the cluster, and the record stays readable. `virga operation abandon` refuses a record whose holder still runs on this host and names the process, which would overwrite the abandon as it ends.
- **Entries have names.** The log refers to a gate, step, wait or postcondition by its name, unique within its kind, so a plan that gained a step still knows which of the others ran.
- **A restore ends it.** Restoring a layer or deleting an environment abandons the environment's unfinished operation and says so, because the cluster it described is gone. The records stay readable. A restore refuses, before any machine stops, an operation whose holder still runs on this host, as `virga operation abandon` does.

A record names its cluster. An environment is named by its name and by the id it got when it was created, so a new environment under an old name inherits nothing. A real cluster is named by the fingerprint of its certificate, and before bootstrap has formed it, by the name given to `--cluster`. A record is local to the machine that ran the operation, see Limitations.

A run's record and what its steps keep, [The model and checks](2026-12-29-model-and-checks-design.md), are under one name for the whole run. A real cluster that bootstrap forms has no certificate when the run starts, so both are under `remote:<name>`, `<name>` being what `--cluster` was given:

- **Bootstrap's last step moves what the modules kept** to the cluster's fingerprint, where every run through the new remote looks. The record stays where it is.
- **An unfinished record under `remote:<name>`** also refuses a run through the remote `<name>`, which finds the cluster by its fingerprint.
- **A resume reads the cluster at its topology's addresses** when the record is under `remote:<name>` and its operation forms the cluster. Every other resume on a real cluster goes through the remote, with the cluster's certificate expected.

## Carried out by a command or by hand

An operation can be carried out by an external command, [The adapter](2026-12-29-adapter-design.md), or by a person, [The harness](2026-12-29-harness-design.md), in place of its plan's gates and of the steps without `Keeps`. The run refuses a cluster with an unfinished operation as every run does, builds the plan for its postconditions and its notes, and prints the notes. A dry run and a run on a real cluster print the summary too and list the steps with `Keeps`, as a plan's own run lists its steps, who carries it out, `command <path>: to do` or `by hand: to do`, and the postconditions, and a real cluster asks for the confirmation. Then those steps run, in plan order and with no record. When one fails or the run is interrupted during it, the command never starts and the person is never asked. Then the operation is carried out, and its postconditions are waited for as one wait named `postconditions`, 5 minutes, as any plan's are. The run ends with `operation <module>.<operation>: done`. A plan without a postcondition has nothing to check, as a join's of a node the topology lacks, so the run fails once the operation is carried out and says that nothing was checked and that whether it is done isn't known.

A run by hand reads every 2 seconds whether the person continued. A read that fails is made again until the run ends, and is printed unless it failed the same way as the one printed last.

Such a run writes no record. The engine has none of the command's or the person's steps to resume from, and a command's refusal changed nothing on the cluster. What the steps with `Keeps` kept before the command started stays. A resume that a command or a person would carry out is refused with exit code 2, since there is no record to go on from.

## Detached operations

There is no daemon. `--detach` plans and asks in the foreground, then hands the record over to a process of its own:

1. The run observes, evaluates the gates, prints the plan, asks for the confirmation on a real cluster and writes the record, as any run does. It prints the plan on an environment too, since another process carries it out.
2. In place of carrying the plan out, it leaves the record held by no process and releases the environment's lock.
3. It starts the same binary again as `virga operation resume <id> --yes`, in a session of its own, with `VIRGA_DETACHED=1` and its stdout and stderr in `detached.stdout` and `detached.stderr` of the run's directory. The `--yes` passes on the confirmation that was just given for that record and those arguments.
4. It returns once the record has the new process's run, and prints `operation <id>: detached, virga operation wait <id> waits for it`, with exit code 0.

The background process takes the environment's lock, on an environment, runs the operation and writes its record as it goes, as any resume does.

- **`--detach` needs no `--yes`,** since the foreground asks. A refusal comes from the foreground, with exit code 2 and no record.
- **A process that ends before it took the record** fails the command with exit code 1. The command copies both files to its own stdout and stderr, says the operation is unfinished and names `virga operation resume <id>` and `virga operation abandon <id>`. It never says `detached` then.
- **`virga operation resume <id> --detach`** works the same way.
- **`--detach` with `--dry-run` is a usage error.** An operation a command or a person carries out is refused with `--detach`, exit code 2, since it keeps no record to go on with. So is one whose client key has a password, [The adapter](2026-12-29-adapter-design.md), since the background process has no terminal to ask at.

`virga operation wait <id>` reads the record every second until the operation has ended or `--timeout` passes, 5 minutes by default. An operation has ended once it is done, abandoned, or unfinished with no process left that may run it, so a wait on one whose process died returns at once. One held by a process of another host counts as running, since this host can't tell whether that process is gone. A long operation is waited for in pieces that fit a tool's time limit, by running `wait` again for as long as it exits 3. `show` and `log` read the same record.

| Exit code | `virga operation wait` |
|---|---|
| 0 | the operation is done, `operation <id>: done` |
| 1 | it ended unfinished, with its failure or `its process is gone` and how it goes on, or it was abandoned, or its record couldn't be read. For a detached process that is gone it names its output, the `detached.stderr` of the run that started it. It looks for one at the operation's last run and the one before it only. |
| 2 | a usage error, or an id no record has |
| 3 | it was still running when the timeout passed: `operation <id> is still running after <timeout>, at <kind> <name>`, the last entry of its log |

A script can then loop on 3, and `wait && next` can't take a timeout for done.
