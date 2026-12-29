# Logging and error reporting

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

## What a run prints

Output is quiet. A run prints one line per step and wait and one for the gates that hold, and a wait adds a line only when what it's waiting for changes. `--format json` prints the same events as JSON lines, one for each gate.

The lines of a plan's section are indented under its heading, `[2/7] node-2`, and the postconditions have the last. A plan without sections prints its entries with no heading and no indent. The items of a note follow it, wrapped at 100 columns. In JSON each event has its `section`, a note's `items` and, for a step or a wait that ended by itself, the `seconds` it took.

The gates that held at once share the line `27 gates ok`, or `25 of 27 gates ok` when others didn't, and each of those has its own. An operation's lines name the entry and how it stands: `gate <name>: ok`, `waiting, <report>`, `refused, <reason>` or `not judged, it waits on the gate <name>`, `note <text>`, `step <name>: done`, `done already` or `failed, <error>`, `wait <name>: waiting, <report>`, `done` or `failed, <reason>`, and `post <name>: ok`. A line a step says while it runs carries the step's name. An entry that took 10 seconds or longer ends with how long, `step evacuate node-2: done, 1m12s`, but for a wait that ran out, whose reason has it. A run that ends done prints `operation <id>: done`, one that detaches `operation <id>: detached, virga operation wait <id> waits for it`, and one that fails ends its error with `virga operation resume <id>` and `virga operation abandon <id>`.

An operation a command or a person carries out, [Operations](2026-12-29-operations-design.md), prints who does in place of its steps: `command <path>: <message>` for the command's progress, then `command <path>: done`, `refused, <reason>` or `failed, <error>`, or after the runbook `by hand: done` or `failed, <error>`. Its postconditions follow, and `operation <module>.<operation>: done`, since it has no record id. A scenario's faults and probes print `fault <fault> <node>: done` and `probe <container> on <node>: started`.

A dry run, a run on a real cluster, a resume and a detached run list the plan before any step, and on a real cluster the confirmation comes after the list. The list is a header, the plan's summary, [Operations](2026-12-29-operations-design.md), with how many steps there are to do, the entries by section with each step `to do` or `done already`, and a line per postcondition, `to check`. A caution of the summary starts with `caution: `. The confirmation has the header and the summary right above it once more, since the entries can be longer than a screen. The header names the cluster:

| Cluster | Header |
|---|---|
| an environment | `plan <operation> on <env>: <n> nodes` |
| a real cluster | `plan <operation> on <remote>: <address>, certificate <fingerprint>, <n> members` |
| a real cluster before bootstrap has formed it | `plan <operation> on <remote>: not formed yet, <n> nodes` |
| a real cluster that gives no list of its members, on a resume | `plan <operation> on <remote>: cluster <fingerprint>, <n> nodes, the cluster didn't list its members: <address>: <why>` |

Where stdout is a terminal the lines are colored, as the help is, [Command line interface](2026-12-29-cli-design.md): the kind of an entry by what it does, how it stands by whether it is good, a caution, and a section's title. The text is the same without colors, so nothing is said by a color alone.

A first run on an environment asks no confirmation and lists nothing, since its lines say the same as each entry ends. A refusal is one error, `refused, nothing changed: <reason>`, with exit code 2.

Everything else goes to the run's log: every request Virga sends, every command and its full output. An answer that isn't HTTP is quoted neither there nor in an error, since it can have a secret. Its error is `the answer isn't HTTP or broke off (<type>)`, with the type of the error it caused. Each run has a directory, `<state>/virga/runs/<id>/`, and a failure prints its path. `virga operation log <id>` prints how each entry of an operation's runs ended, in the same layout, and under each run the path of its full log. Its help and that of `virga operation` say where the full logs are.

## Errors name the next step

An error says what happened, why, and the command or flag that gets past it. A refusal says what would make the gate pass. Nothing ends with a bare "failed". Nothing Virga prints names a file of its documentation, such as this one, which a user of the binary doesn't have. `just check` fails on one.

## A diagnosis on every timeout

Every wait has a deadline. When one passes, the run prints what each member sees on its own, because "the cluster doesn't answer" is never the useful part:

| Per member | From |
|---|---|
| whether it answers, and on which API | a request to its own address |
| what it thinks the membership is, and its database role | its own Incus API |
| the status of each pool on it | its own Incus API |
| the tail of its incus-osd and Incus journals | its IncusOS API, `GET /1.0/debug/log`, by whichever route of [incusos](2026-12-29-module-incusos-design.md) answers |
| on a virtual cluster, when no route answers: its journals through the agent, and its console log | the host's Incus API |

Each loaded module adds its own lines for what it observes. A member stuck at boot then shows up as "node-1 answers but can't reach the database leader" in the first minute.

The diagnosis starts from the last whole observation. When the deadline passed before any observation finished, it covers the nodes of the earlier model, [The model and checks](2026-12-29-model-and-checks-design.md). Without one it covers those the target knows without reading anything, an environment's from its topology and a real cluster's by its remote's addresses and its topology's, and the wait's last report says no observation finished within the deadline.
