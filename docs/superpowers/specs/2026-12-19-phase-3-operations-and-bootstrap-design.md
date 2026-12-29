# Phase 3: operations and bootstrap

**Delivers:** plans, the runtime, operation records and resuming. Operation specs and their path to the CLI, with `--dry-run`, `--yes` and the exit codes. Hooks and the order among modules. Parallel installs. `virga cluster bootstrap` and `join` with the incusos module's storage part. A wait's remedy, `virga <module> <check>` and what a module keeps. When no observation finished, the cluster module's diagnosis of a wait behind `--cluster` names each member by its member name. The run's log holds the requests the `virga env` commands send to the `virga` host, to each node's IncusOS API and to the release server, the commands run through the Incus agent, and the console reads, as [Logging and error reporting](2026-12-29-logging-and-errors-design.md) says.

Bootstrap's step 6 and its `--cluster <name>` need a real topology and came with phase 7.

**Proven by:**
- Three nodes install in parallel and bootstrap forms the reference cluster with its `data` pool. `TestClusterBootstrap`, its `create`, `resume` and `formed` steps.
- `--dry-run` changes nothing, and a second run finds every step done. `TestClusterBootstrap`'s `dryrun` and `again` steps, and `TestDryRun`.
- A bootstrap killed halfway resumes from its record. `TestClusterBootstrap`'s `killed` and `resume` steps, and in `runtime` the `TestResume` tests and `TestLogSurvivesAKill`.
- `--founder node-2` forms the same cluster. `TestClusterBootstrap`'s `founder` step.
- Decide tests against recorded models, the drive rule's gates among them. `TestDecideOnRecordedModels` in `cluster` and `TestDriveRuleOnRecordedModels` in `incusos`, on `three-installed.json`, `founded.json` and `clustered.json` in `test/models`.
- A test-only module that implements every hook shows that all gates run before any step and that the order among modules holds. That module is `test/hooked`. Loaded twice, as `a` and `b`, it takes part in `TestClusterBootstrap`, whose `killed` step finds every gate logged before the first step and whose `hooks` step finds `a`'s steps before `b`'s. `TestGatesAllRunBeforeAnyStep` and `TestHooksRunInModuleOrder`.
- A node joins with its drive wiped, after a bootstrap killed before it got its storage, and a join that names another node's drive in `--wipe` is refused with nothing changed. `TestClusterBootstrap`'s `join` step.

Every step of `TestBootstrap` ran on release 202612192303, with Incus 7.8.

**Settles:** a failed join leaves the node's certificate trusted, as [Virga design](2026-12-18-virga-design.md) reports. On Incus 7.7 and 7.8, releases 202612151427 and 202612192303, `TestBootstrap`'s `settles` step saw a join that failed on its pool's source leave the node's server certificate in the trust store, and the resume's clear step delete it. The Incus source at 7.7.0 and 7.8.0 shows the trust set up before the pools and never taken back, and a second trust of the same certificate ignored, which the test didn't reach because the clear step came first. [cluster](2026-12-29-module-cluster-design.md) has what the join does about it.
