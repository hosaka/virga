# Real clusters

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then, of [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed) and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

Nothing touches a real cluster unless `--cluster <remote>` names it. The remote is one the Incus client already has. Only an operation that forms a cluster, bootstrap, takes the name of one it doesn't have yet, below. Virga never uses the client's default remote: a default that points at production would turn a slip into a change on production.

| Rule | Why |
|---|---|
| Only the `--cluster` flag selects a real cluster. No environment variable does. | A variable left set in a shell is a default remote by another name. |
| An operation that changes a real cluster needs `--yes`, or the word `yes` typed at a terminal. | [Command line interface](2026-12-29-cli-design.md) has the rule for a stdin that isn't a terminal. |
| Commands that only read need neither. | `virga status --cluster home` is safe by construction. So is `virga init --cluster home`, which sends GET requests alone and changes nothing on the cluster. |
| The plan's header names the cluster before the confirmation: remote, address, certificate fingerprint and member count, or before bootstrap has formed it, the node count. The plan is listed with `--yes` too. | The operator confirms a cluster, not a flag. |
| Virga uses the remote's own client certificate and never adds one to a real cluster's trust store. | It gets the access the operator already has and no more. |
| A remote the client doesn't have, except for bootstrap, one that isn't the Incus API over `https://`, and one that logs in with OIDC are refused with exit code 2 before anything is reached. The refusal names the remote and what gets past it. | A remote Virga can't use with its own client certificate is a slip, not a failure. |
| A remote's addresses are all read at once by the core's observation, [The model and checks](2026-12-29-model-and-checks-design.md), which takes the first member that answers. A module's own connection to the cluster tries the address that answered the run last first, while it is one of them. Then it tries the others in order, the one that last worked for the Incus client first, as the client tries them. | The first address may be the member that's down, and each connection that starts there waits about 5 seconds for it. |
| Each node is reached at its own address first. | Incus can forward IncusOS API calls with `?target=`, but then one node's state depends on another's health. The removal gate "nothing answers at :8443" needs the direct probe. [incusos](2026-12-29-module-incusos-design.md) has the routes that follow when Incus on a node is starting or down. |
| Faults and the harness accept an environment, never a real cluster. | The compiler rules out killing a production node from a test. |

## Before the cluster has a remote

A real cluster that isn't formed has no remote and no certificate to expect. `virga cluster bootstrap --cluster <name>` therefore reads it at the addresses its topology gives the nodes, [The topology](2026-12-29-topology-design.md).

- **The certificate the client presents to `<name>`** is what the nodes have to trust: `client.crt`, unless the client has a `clientcerts/<name>.crt` with its key. `virga incusos media` put `client.crt` into their seeds, [incusos](2026-12-29-module-incusos-design.md). Its `--remote` takes a remote the client has and refuses this one, so an image never has the other certificate before the cluster is formed. Without any the bootstrap is refused, and the refusal names `incus remote generate-certificate`.
- **The servers aren't verified** for the whole bootstrap, its joins and a resume of it included, [Limitations](../../ROADMAP.md#limitations). The certificate the last step stores is the one the founder's address presents, read over such a connection. Every run through the remote then expects it.
- **The name** has to be one an Incus remote can have: not empty, not one the client keeps for itself, not `images`, [The adapter](2026-12-29-adapter-design.md), and without `:`, `=` or `/`.
- **A topology whose nodes have no addresses,** Virga's reference topology for one, is refused.

A node that joins a cluster that is formed presents its own certificate as well, while Virga expects the cluster's from every member. Such a node is trusted by its fingerprint:

- **Only a node of the topology that isn't a member is read unverified,** and only at its topology address. A node at a member's address isn't, whatever its name. Members and the remote's addresses are held to the cluster's certificate in the same observation, so a node that comes back at an address the remote still has is never taken for the cluster.
- **One connection per such node is unverified in an observation.** Its TLS handshake gives the certificate the node presents, and nothing is asked over it. The observation's other reads of the node are held to that certificate.
- **The plan notes it before the confirmation,** as `<node> at <address> presents the certificate <SHA-256>, which nothing has verified`. A bootstrap through the remote of a formed cluster joins the nodes that aren't members the same way, each with the same note and held to its certificate.
- **From the plan on, the run holds the node to that certificate.** A request to it fails when it presents another one, so neither a change nor the join token goes to a machine that took its address since. A node the plan has no certificate of isn't read unverified any more.
- **A resume holds it to the certificate in the record's model,** whatever the node presents then.
- **Once the cluster lists the node as a member,** Virga expects the cluster's certificate from it, as from every member.
- **Until then it has a say in its own join, and in whether a bootstrap runs.** A bootstrap through the remote of a formed cluster has that join in its plan, and its gates read every node. So what such a node answers can refuse the bootstrap, its release at the gate `one release`, [cluster](2026-12-29-module-cluster-design.md), and, where the cluster has a LINSTOR controller, its staged satellite at linstor's gate `<node>'s satellite is the controller's version`, [linstor](2026-12-29-module-linstor-design.md). It can't change what is done on the other nodes, and the version that a controller needs, `linstor.StagedVersion`, goes by the members alone. An update reads no index from a server it names, its `incus-linstor` refuses no update and no reboot, and the port it reports for its fallback listener is tried on no other node, [incusos](2026-12-29-module-incusos-design.md). The incusos module's checks judge every node, and they fail on it whatever it answers, as on a node that doesn't.

A command that only reads, `virga status` for one, has no plan, so each of its observations takes the certificate the node presents then. The table of `virga status` gives its SHA-256 in the column `OWN CERTIFICATE`, followed by `unverified`.

## Operations never use the incus-agent

Real nodes have no agent. A virtual node has one because the engine enables it, and only the substrate, faults and the diagnosis of a failure use it. An operation that passed on a virtual cluster therefore can't depend on something real hardware lacks.

| An operation needs | On both kinds of cluster |
|---|---|
| a node's journal | the IncusOS API, `GET /1.0/debug/log` with `unit` and `boot` |
| to restart Incus on a node | the IncusOS API, `POST /1.0/applications/incus/:restart` |
| to run something in an OVN central | the Incus exec API, in the instance |

Enabling the agent makes a virtual node report a degraded security state. The incusos module's checks expect that on a virtual cluster and nowhere else.
