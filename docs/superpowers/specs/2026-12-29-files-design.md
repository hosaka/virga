# What Virga reads and writes

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then.

On the machine that runs Virga:

| What | Where | Lifetime |
|---|---|---|
| the release store | `<cache>/virga/releases/<version>/` | until removed. Deleting it costs a download. |
| the release that last passed the system tests on a channel, which only a CI run writes, [Virga's own tests](2026-12-29-own-tests-design.md) | `<cache>/virga/passed-<channel>`, one line with the version | until removed. Deleting it costs one nightly run of a build that had passed. |
| the launcher's builds | `<cache>/virga/builds/<hash>/`, mode 0700, the binary and the lock its builds take. `<hash>` is of the `virga/` directory's absolute path. | until removed. Deleting it costs a build. |
| the provider plugins tofu fetched, [tofu](2026-12-29-module-tofu-design.md) | `<cache>/virga/tofu/plugins` | until removed. Deleting it costs a download of 10 MB. |
| operation records | `<state>/virga/operations/<id>/` | until `virga operation delete` |
| run logs | `<state>/virga/runs/<id>/` | until removed |
| a run's workspace | `<state>/virga/runs/<id>/workspace/`, the staged copy in `copy/` and the tool's own files in `scratch/`, [Working with your HCL](2026-12-29-seam-design.md) | with the run's log. After an apply that was cut short or whose state is over the allowance, `scratch/` holds the only copy of that state in `terraform.tfstate`, [The model and checks](2026-12-29-model-and-checks-design.md). When one that was cut short had started from a state over the allowance, `terraform.tfstate.started` holds that one, and the document names it. Deleting them then costs the state, and the next apply fails until a layer is restored. An `errored.tfstate` there, [tofu](2026-12-29-module-tofu-design.md), is the only copy of what tofu couldn't save. Deleting it costs that state, and the next apply needn't fail. |
| what modules keep about a real cluster | `<state>/virga/clusters/<fingerprint>/`, and `clusters/remote:<name>/` until bootstrap has formed it, [Operations](2026-12-29-operations-design.md) | until removed. [The model and checks](2026-12-29-model-and-checks-design.md) says what is lost with it. |
| the client configuration an external command, `virga env shell` or tofu gets | `$TMPDIR/virga-incus-*/`, mode 0700, [The adapter](2026-12-29-adapter-design.md) | removed when the command, the shell or tofu's step ends. A Virga that is killed leaves it behind, with the decrypted key when the client's key has a password. |
| an install image | what `virga incusos media` was given as `--output`, mode 0600, [incusos](2026-12-29-module-incusos-design.md) | yours |

A build embeds its topology, so it holds what `hardware` does, and only you can read it. Go's own build cache holds a copy too, as private as your cache directory is.

`<cache>` is `$XDG_CACHE_HOME` or `~/.cache`. `<state>` is `$XDG_STATE_HOME` or `~/.local/state`.

Virga keeps no configuration of its own in the home directory. A real cluster is named by an Incus remote, read from the Incus client's configuration. Virga writes that configuration only as a step of an operation, shown in the plan like any other: bootstrap adds the new cluster's remote, and a removal drops the removed member's address from the remote, [cluster](2026-12-29-module-cluster-design.md).
