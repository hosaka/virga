package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/topology"
)

// envKind is the kind of the events the env commands print of their own.
const envKind = "env"

func (a *app) envCommand() *cobra.Command {
	group := &cobra.Command{
		Use: "env",
		// What a first user types without env.
		SuggestFor: []string{"list", "create", "shell"},
		Short:      "Create, run and delete environments, the virtual clusters that Virga tests on",
		Long: `Create, run and delete environments. An environment is a virtual cluster that Virga
builds for tests. It has a virtual machine for each node of the topology, and a test
network. These commands never reach a real cluster.

An environment is the project virga-<name> on the Incus server that your Incus client
has as the remote virga. The project holds the machines, the network and everything that
Virga knows about the environment.

The environment has the topology's name, unless you give another one. Give the name as
an argument here, not with --env.

Virga saves the state of an environment at several points of its build. Such a saved
state is called a layer. You can go back to a layer, which is faster than to build the
cluster again. virga env snapshot has the commands for that.

The layers here, from the first to the last, are ` + layerNames(a.knownLayers()) + `.

The layer empty has new machines without a system, and installed has IncusOS on every
node.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga env create
  virga env create --layer clustered
  virga env stop
  virga env start
  virga env snapshot restore clustered
  virga env rebuild clustered
  virga env list
  virga env delete ` + a.topology.Name,
		Args: cobra.NoArgs,
		RunE: help,
	}

	takesNoTarget(group, "An env command takes the environment's name as its argument, and never reaches a real cluster")
	group.AddCommand(a.envCreateCommand(), a.envDeleteCommand(), a.envListCommand(), a.envShowCommand(), a.envStartCommand(), a.envStopCommand(),
		a.envShellCommand(), a.envContinueCommand(), a.envReinstallCommand(), a.envRebuildCommand(), a.envUnlockCommand(), a.envSnapshotCommand())

	return group
}

func (a *app) envCreateCommand() *cobra.Command {
	var (
		top, version string
		settings     env.Settings
	)

	// The machines of empty have no system to start.
	built := a.knownLayers()[1:]

	cmd := &cobra.Command{
		Use:   "create [name]",
		Short: "Create an environment and start it",
		Long: `Create an environment, which is a virtual cluster for tests, and start it. On the Incus
server that your client has as the remote virga, Virga creates a virtual machine for
each node of the topology and a test network. Then it installs IncusOS on every node. It
reaches no real cluster.

A machine has 4 GiB of memory and a root disk of 50 GiB, unless the topology sets other
sizes.

Virga builds the environment up to the layer installed, or up to the one that you name
with --layer. A layer is a saved state of the environment, and Virga saves each one on
the way.

You can name one of these layers: ` + layerNames(built) + `.

The environment gets the IncusOS release that you give with --release. Without it, that
is the release in the topology, or else the newest one on the channel stable. Virga
downloads what it needs into the release store, which virga release --help describes.

The machines are on Virga's own storage pool, virga, which Virga creates when it first
needs it. With --pool they are on an existing pool that you name. Virga uses that pool
and never changes it.

IncusOS needs Secure Boot. Incus has two kinds of UEFI firmware for virtual machines,
and it depends on the host which one gives IncusOS its Secure Boot. Virga finds that
out. To choose it yourself, give --secureboot for Incus's Secure Boot firmware, or
--secureboot=false for the generic one, which can have Secure Boot too. The environment
keeps its pool and its firmware.

While the command runs, the environment is locked, and other commands can't change it.
If the command fails, the environment stays as the failure left it. Delete it with virga
env delete <name>.

Exit codes:
  0  the environment is built up to the layer, and runs
  1  the environment couldn't be created, built or started
  2  refused with nothing changed: a usage error, an unknown layer, no remote named
     virga, an environment of that name exists, a virga that can't tell what code it was
     built from, or a layer that needs a copy of your repository when Virga can't make
     one`,
		Example: `  virga env create
  virga env create --layer clustered
  virga env create lab --release 202612151427
  virga env create --pool fast`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			if top == layer.Empty.Name() {
				return usage{errors.New("--layer can't be empty, because the machines of that layer have no system to start. Name installed or a layer above it")}
			}

			name := argOr(args, a.topology.Name)

			err := env.CheckName(name)
			if err != nil {
				return usage{err}
			}

			w := engine.Want{Name: name, Settings: settings, Layer: top, New: true, Command: cmd.CommandPath(), FindSecureBoot: !cmd.Flags().Changed("secureboot")}

			return a.envCreate(cmd.Context(), w, version)
		}),
	}

	flags := cmd.Flags()
	flags.StringVar(&top, "layer", layer.Installed.Name(), "the layer to build up to, one of "+layerNames(built))
	flags.StringVar(&version, "release", "", "the IncusOS release to install (default the topology's, else the newest on stable)")
	flags.StringVar(&settings.Pool, "pool", "", "an existing storage pool for the machines (default Virga's own pool, virga)")
	flags.BoolVar(&settings.SecureBoot, "secureboot", false, "use Incus's Secure Boot firmware, or with =false the generic one (default the one that IncusOS boots on)")

	return cmd
}

// howToDelete is err of a create that left the environment name, with how to delete it unless err says that itself.
func howToDelete(err error, name string) error {
	if errors.Is(err, install.ErrSecureBoot) {
		return err
	}

	return fmt.Errorf("%w. Environment %s is left as the failure left it, virga env delete %s removes it", err, name, name)
}

// envCreate creates the environment w names with its lock at the release version, builds it to w's layer, starts it and unlocks it.
func (a *app) envCreate(ctx context.Context, w engine.Want, version string) error {
	h, r, err := a.hostRun()
	if err != nil {
		return err
	}

	// Before Ensure, so a name that's taken is refused before any pool is made.
	err = env.CheckFree(h, w.Name)
	if err != nil {
		return err
	}

	w.Layers = a.layersAt(r, version)

	e, err := r.Ensure(ctx, h, w)
	if e == nil {
		return err
	}

	if err == nil {
		err = r.StartEnv(ctx, e)
	}

	unlockErr := e.Unlock()

	if err != nil {
		return errors.Join(howToDelete(err, w.Name), unlockErr)
	}

	if unlockErr != nil {
		return unlockErr
	}

	a.say(envKind, fmt.Sprintf("environment %s is installed at %s", w.Name, e.Release))

	if w.Layer != layer.Installed.Name() {
		a.say(envKind, fmt.Sprintf("environment %s is at layer %s", w.Name, w.Layer))
	}

	return nil
}

func (a *app) envRebuildCommand() *cobra.Command {
	var version string

	cmd := &cobra.Command{
		Use:   "rebuild <layer> [name]",
		Short: "Build a layer of an environment again",
		Long: `Build a layer of an environment again, even if the saved one is still current. A layer
is a saved state of the environment. What you changed in the environment is lost, and
the environment is left stopped at the new layer. The command doesn't ask you to
confirm.

This can delete the whole environment with all of its snapshots, also those from virga
env snapshot create. That happens if you name the layer empty, or if empty is no longer
current, because every other layer is built on it. Virga then creates the environment
again under the same name, with a new id.

Virga goes back to the highest layer below that is current, and builds each layer from
there up to the one that you name. A layer is current while nothing that it was built
from changes. After each layer Virga stops the cluster and takes a snapshot. If the
environment has an unfinished operation, Virga abandons it and says so.

The layers here, from the first to the last, are ` + layerNames(a.knownLayers()) + `.

--release changes the release of the environment and builds from installed up. The
snapshots of the old release stay until you delete them with virga env snapshot prune.

While the command runs, the environment is locked, and other commands can't change it.

Exit codes:
  0  the layer is built, and the environment is stopped at it
  1  a build failed
  2  refused with nothing changed: a usage error, an unknown layer, no remote named
     virga, an environment that doesn't exist or that this version of Virga can't read,
     one that is in use, a virga that can't tell what code it was built from, or a layer
     that needs a copy of your repository when Virga can't make one`,
		Example: `  virga env rebuild clustered
  virga env rebuild clustered lab --release 202612151427`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			w := engine.Want{Name: argOr(args[1:], a.topology.Name), Layer: args[0], Rebuild: true, Command: cmd.CommandPath()}

			return a.envRebuild(cmd.Context(), w, version)
		}),
	}

	cmd.Flags().StringVar(&version, "release", "", "the IncusOS release to build on (default the environment's own)")

	return cmd
}

// envRebuild builds w's layer again on the environment w names at the release version, and leaves it stopped and unlocked.
func (a *app) envRebuild(ctx context.Context, w engine.Want, version string) error {
	h, r, err := a.hostRun()
	if err != nil {
		return err
	}

	// Ensure would create an environment the host has none of.
	_, err = env.Open(h, w.Name)
	if err != nil {
		return err
	}

	w.Layers = a.layersAt(r, version)

	e, err := r.Ensure(ctx, h, w)
	if e != nil {
		err = errors.Join(err, e.Unlock())
	}

	if err != nil {
		return err
	}

	a.stoppedAt(w.Name, w.Layer)

	return nil
}

func (a *app) envDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete an environment and everything in it",
		Long: `Delete an environment and everything in it: its machines with their volumes and
snapshots, its test network and its project. The storage pool stays. The command doesn't
ask you to confirm.

If another process uses the environment, the command is refused. If the environment is
locked by a process on this host that is gone, Virga takes the lock over and says so.

If the environment has an unfinished operation, Virga abandons it and says so. Its
record stays, and virga operation show still shows it.

Exit codes:
  0  the environment is gone, or there was none of that name
  1  the environment couldn't be deleted
  2  refused with nothing changed: a usage error, no remote named virga, or an
     environment that is in use`,
		Example: `  virga env delete ` + a.topology.Name,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			return a.envDelete(args[0])
		}),
	}
}

// envDelete deletes the environment, says whose dead lock it took over, and abandons the environment's unfinished operation.
func (a *app) envDelete(name string) error {
	h, r, err := a.hostRun()
	if err != nil {
		return err
	}

	unfinished, err := unfinishedOn(h, r.Records(), name)
	if errors.Is(err, env.ErrNotFound) {
		a.say(envKind, fmt.Sprintf("environment %s doesn't exist", name))

		return nil
	}

	if err != nil {
		return err
	}

	takenFrom, err := env.Delete(h, name)
	if takenFrom != nil {
		a.tookOver(takenFrom)
	}

	if err != nil {
		return err
	}

	a.say(envKind, fmt.Sprintf("environment %s is deleted", name))

	if unfinished == nil {
		return nil
	}

	// The environment is gone, so an abandon that was refused failed.
	err = r.Records().Abandon(unfinished.ID)
	if err != nil {
		return fmt.Errorf("abandoning the unfinished operation %s: %v", unfinished.ID, err)
	}

	a.say(envKind, fmt.Sprintf("abandoned the unfinished operation %s, %s", unfinished.ID, unfinished.Operation))

	return nil
}

// unfinishedOn is the unfinished operation of the environment, nil for one of another schema, whose id this Virga doesn't read.
func unfinishedOn(h *substrate.Host, records *engine.Records, name string) (*engine.Record, error) {
	e, err := env.Open(h, name)
	if errors.Is(err, env.ErrSchema) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return records.Unfinished(engine.ForEnv(e).ID)
}

// envColumns are env list's columns.
var envColumns = []column[env.Summary]{
	{'n', "NAME", func(s env.Summary) string { return s.Name }},
	{'S', "STATE", machinesText},
	{'r', "RELEASE", func(s env.Summary) string { return s.Release }},
	{'N', "NODES", func(s env.Summary) string { return strconv.Itoa(s.Nodes) }},
	{'s', "SUBNET", func(s env.Summary) string { return s.Subnet }},
	{'c', "CREATED", func(s env.Summary) string {
		if s.Created == nil {
			return "-"
		}

		return timeText(*s.Created)
	}},
	{'f', "FROM", func(s env.Summary) string { return cmp.Or(s.From, "-") }},
	{'l', "LOCK", func(s env.Summary) string { return lockText(s.Holder) }},
}

// machinesText is whether the environment's machines run, with how many when only some do.
func machinesText(s env.Summary) string {
	switch s.Running {
	case 0:
		if s.Machines == 0 {
			return "no machines"
		}

		return "stopped"
	case s.Machines:
		return "running"
	default:
		return fmt.Sprintf("%d of %d running", s.Running, s.Machines)
	}
}

func (a *app) envListCommand() *cobra.Command {
	columns := newColumns(envColumns...)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the environments",
		Long: `List the environments by name. An environment is a virtual cluster that Virga built for
tests.

A test leaves its cluster running, and a running environment takes the memory of all its
nodes. Stop it with virga env stop.

` + columns.help() + `
STATE says whether the machines run. SUBNET is the test network. CREATED and FROM say
when the environment was created, and from which directory. If FROM is -, an older
version of Virga created it. LOCK is the process that uses the environment, or - if none
does.

The list also has the environments that this version of Virga can't read, so that you
can delete them with virga env delete.

json and yaml print everything about every environment, whatever -c says.

Exit codes:
  0  listed
  1  the environments couldn't be listed
  2  refused: a usage error, or no remote named virga`,
		Example: `  virga env list
  virga env list -c nScf
  virga env list --format csv`,
		Args: cobra.NoArgs,
		RunE: a.runs(func(*cobra.Command, []string) error {
			h, err := substrate.Connect()
			if err != nil {
				return err
			}

			list, err := env.List(h)
			if err != nil {
				return err
			}

			header, rows := columns.table(list)

			return render(a.stdout, a.format, header, rows, list)
		}),
	}

	cmd.Flags().VarP(columns, "columns", "c", "the columns to print, by letter")

	return cmd
}

func (a *app) envShowCommand() *cobra.Command {
	f := format(formatYAML)

	cmd := &cobra.Command{
		Use:   "show [name]",
		Short: "Show everything that Virga knows about an environment",
		Long: `Show everything that Virga knows about an environment, as YAML, or as JSON with --format
json:

  - its id, its release, its test network and the version of its stored data, called
    schema
  - its storage pool and its Secure Boot setting
  - the directory and the topology that it was created from
  - the layer that its machines run from, and who last used the cluster since then
  - the process that has it locked
  - the address and the MAC address of each node
  - the nodes that a test destroyed, which virga env start leaves off

The output never has the environment's client key, and leaves its certificate out.

Exit codes:
  0  shown
  1  the environment couldn't be read
  2  refused: a usage error, a format other than yaml and json, no remote named virga,
     or an environment that doesn't exist or that this version of Virga can't read`,
		Example: `  virga env show
  virga env show ` + a.topology.Name + ` --format json`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			if f != formatYAML && f != formatJSON {
				return refusal{fmt.Errorf("env show prints yaml or json, not %s", f)}
			}

			h, err := substrate.Connect()
			if err != nil {
				return err
			}

			e, err := env.Open(h, argOr(args, a.topology.Name))
			if err != nil {
				return err
			}

			doc, err := envDocumentOf(e)
			if err != nil {
				return err
			}

			return render(a.stdout, f, nil, nil, doc)
		}),
	}

	// It shadows the root's --format, whose default is table.
	cmd.Flags().Var(&f, "format", "the format of the output, yaml or json")

	return cmd
}

// envDocument is what env show prints of an environment, without its client key or certificate.
type envDocument struct {
	Name       string             `json:"name"`
	ID         string             `json:"id"`
	Schema     string             `json:"schema"`
	Release    string             `json:"release"`
	From       string             `json:"from"`  // "" when it isn't recorded
	Layer      *env.LayerRef      `json:"layer"` // nil when none is set
	Subnet     netip.Prefix       `json:"subnet"`
	Pool       string             `json:"pool"`
	SecureBoot bool               `json:"secureboot"`
	Lock       *env.Holder        `json:"lock"`
	Use        *env.Use           `json:"use"`  // nil when none is recorded since the layer was put there
	Lost       []string           `json:"lost"` // empty, not null, when no node is lost
	Nodes      []nodeDocument     `json:"nodes"`
	Topology   *topology.Topology `json:"topology"`
}

// nodeDocument is a node of envDocument.
type nodeDocument struct {
	Name    string     `json:"name"`
	Address netip.Addr `json:"address"`
	MAC     string     `json:"mac"`
}

// envDocumentOf is the document of an environment Open read, whose schema is this Virga's.
func envDocumentOf(e *env.Env) (envDocument, error) {
	running, err := e.Layer()
	if err != nil {
		return envDocument{}, err
	}

	lost, err := e.Lost()
	if err != nil {
		return envDocument{}, err
	}

	use, err := e.Use()
	if err != nil {
		return envDocument{}, err
	}

	nodes := make([]nodeDocument, 0, len(e.Topology.Nodes))
	for _, n := range e.Topology.Nodes {
		nodes = append(nodes, nodeDocument{Name: n.Name, Address: e.NodeAddress(n.Name).Addr(), MAC: e.MAC(n.Name)})
	}

	doc := envDocument{
		Name:       e.Name,
		ID:         e.ID,
		Schema:     env.Schema,
		Release:    e.Release,
		From:       e.From,
		Subnet:     e.Subnet,
		Pool:       e.Settings.Pool,
		SecureBoot: e.Settings.SecureBoot,
		Lock:       e.Holder,
		Use:        use,
		Lost:       lost,
		Nodes:      nodes,
		Topology:   e.Topology,
	}

	if running != (env.LayerRef{}) {
		doc.Layer = &running
	}

	return doc, nil
}

func (a *app) envUnlockCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "unlock <name>",
		Short: "Remove the lock of an environment",
		Long: `Remove the lock of an environment, and say whose it was. First make sure that the
command that holds the lock no longer runs. virga env list shows which process that is.
If the command still runs, two commands can change the environment at the same time.

A Virga command locks the environment that it works on, and other commands are refused
for that time. If the process that holds the lock ran on this host and is gone, the next
command takes the lock over by itself. So you need unlock only for a lock from another
host, or for one that Virga can't read.

Exit codes:
  0  the environment is unlocked
  1  the lock couldn't be removed
  2  refused with nothing changed: a usage error, no remote named virga, or an
     environment that doesn't exist`,
		Example: `  virga env unlock ` + a.topology.Name,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			return a.envUnlock(args[0])
		}),
	}
}

// envUnlock removes the environment's lock and says whose it was.
func (a *app) envUnlock(name string) error {
	h, _, err := a.hostRun()
	if err != nil {
		return err
	}

	holder, err := env.ForceUnlock(h, name)
	if err != nil {
		return err
	}

	if holder == nil {
		a.say(envKind, fmt.Sprintf("environment %s wasn't locked", name))

		return nil
	}

	a.say(envKind, fmt.Sprintf("environment %s is unlocked, its lock was held by %s", name, holderText(holder)))

	return nil
}

// hostRun reaches the virga remote, then starts a run that prints the command's lines, with the host's trace in its log.
func (a *app) hostRun() (*substrate.Host, *engine.Run, error) {
	h, err := substrate.Connect()
	if err != nil {
		return nil, nil, err
	}

	r, err := a.startRun(engine.Options{})
	if err != nil {
		return nil, nil, err
	}

	err = trace(h, r)
	if err != nil {
		return nil, nil, err
	}

	return h, r, nil
}

// lockedEnv starts a run on the environment name and runs do on it with its lock taken for cmd, releasing it when do returns.
func (a *app) lockedEnv(cmd *cobra.Command, name string, do func(r *engine.Run, e *env.Env) error) error {
	r, _, e, err := a.startEnv(name)
	if err != nil {
		return err
	}

	return a.locked(cmd, e, func() error { return do(r, e) })
}

// locked runs do holding the environment's lock for cmd, and releases it when do returns.
func (a *app) locked(cmd *cobra.Command, e *env.Env, do func() error) error {
	takenFrom, err := e.Lock(cmd.CommandPath())
	if takenFrom != nil {
		a.tookOver(takenFrom)
	}

	if err != nil {
		return err
	}

	return errors.Join(do(), e.Unlock())
}

// usedByHand records on the environment e that command used its cluster, so no test replaces it unasked.
func usedByHand(e *env.Env, command string) error {
	return e.SetUse(&env.Use{Command: command, Time: time.Now().UTC().Truncate(time.Second)})
}

// layersAt are what the environment's layers are judged and built with at the release version, "" for the environment's own, with r's request log on the release store unless r is nil.
func (a *app) layersAt(r *engine.Run, version string) engine.Layers {
	// Built here and not in Run, since it runs go list.
	if a.code == nil {
		a.code = layerkey.NewHasher(a.dir)
	}

	return engine.Layers{Known: a.layers, Topology: a.topology, Release: version, Store: runStore(r), Code: a.code, Staged: engine.Staged(a.seam, a.dir)}
}

// knownLayers are the layers the binary knows, the engine's first.
func (a *app) knownLayers() []layer.Layer {
	return append([]layer.Layer{layer.Empty, layer.Installed}, a.layers...)
}

// layerNames are the layers' names, with commas between them.
func layerNames(layers []layer.Layer) string {
	names := make([]string, 0, len(layers))
	for _, l := range layers {
		names = append(names, l.Name())
	}

	return strings.Join(names, ", ")
}

// tookOver says whose lock a command took over, a process that is gone.
func (a *app) tookOver(h *env.Holder) {
	a.say(envKind, fmt.Sprintf("took over the lock of %s, whose process is gone", holderText(h)))
}

// lockText is the lock's holder, "-" when it's free.
func lockText(h *env.Holder) string {
	if h == nil {
		return "-"
	}

	return holderText(h)
}

// holderText is "<command> (pid <pid> on <host>)", or "an unknown holder" for a lock Virga can't read.
func holderText(h *env.Holder) string {
	if *h == (env.Holder{}) {
		return "an unknown holder"
	}

	return fmt.Sprintf("%s (pid %d on %s)", h.Command, h.PID, h.Host)
}
