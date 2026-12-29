# Phase 2: the model and status

**Delivers:** the core model and module parts, the incusos and cluster observers, checks, waits with their diagnosis, run logs. The CLI's skeleton with `virga status`, `virga env create`, `delete`, `list`, `show` and `unlock`, `virga release` and `virga model record`. The environment's keys and its lock.

**Proven by:**
- `virga status` on a virtual node, in every format. `TestEnvCLI`, its `status` step.
- A wait that times out prints the diagnosis. Once with the node's machine paused, where the console log is all that's left, `TestEnvCLI`'s `paused` step. Once with Incus stopped on a node whose fallback listener was made active first, where the journals come over the listener, its `fallback` step. Both ran on release 202612151427, with Incus 7.7. A deadline that cuts the first observation short still diagnoses every node, `TestWaitDiagnosesTheKnownNodes`.
- `virga status --cluster <remote>` on the real cluster. It reads and changes nothing, and it is the first entry of [Checked on real hardware](../../ROADMAP.md#checked-on-real-hardware). `TestStatusOnlyReads` and `TestObserveOnlyReads` show on fakes that it sends `GET` requests alone.
- Checks unit-tested against recorded models, `TestChecksOnRecordedModels` in `incusos` and `cluster`, on `installed.json`, `paused.json` and `fallback.json` in `test/models`.
- The lock and the schema check, `TestEnvLock`, `TestEnvLockRace` and `TestEnvSchema`.

The real cluster is read for status only. The recorded models committed to the repository come from virtual clusters.
