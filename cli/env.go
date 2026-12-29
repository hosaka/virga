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

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// envKind is the kind of the events the env commands print of their own.
const envKind = "env"

func (a *app) envCommand() *cobra.Command {
	group := &cobra.Command{
		Use: "env",
		// What a first user types without env.
		SuggestFor: []string{"list", "create", "shell"},
		Short:      "Create, start, stop, snapshot and delete environments, the virtual clusters Virga tests on",
		Long: `Create, start, stop, snapshot and delete environments, the virtual clusters Virga tests on.

An environment is the Incus project virga-<name> on the Incus server of the virga
remote, with its machines, its test LAN and everything Virga knows about it as the
project's config keys. Its name is the topology's unless another is given. The env
commands take it as their argument, not --env.

An environment keeps its layers as snapshots, each the whole cluster at one point of
its build. create builds an environment up to a layer and starts it, stop and start
power its cluster off and on, reinstall installs one node again, rebuild builds a layer
again, and virga env snapshot restores, takes, lists and deletes the snapshots. shell
opens a shell whose incus reaches the cluster, and continue lets a test go on that
waits on a person.

The layers this binary knows are ` + layerNames(a.knownLayers()) + `.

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

	takesNoTarget(group, "An env command takes the environment's name as its argument, and works on the virga remote alone")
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
		Short: "Create an environment, build it to a layer and start it",
		Long: `Create an environment, install its release on every node, build it to the layer
--layer names, installed when it isn't given, and start it.

create makes the environment's project, test LAN and machines and keeps them as the
layer empty, then installs IncusOS on every node at once and keeps the nodes as the
layer installed. It builds each layer above that up to --layer's, keeping each as a
snapshot, and ends with the nodes running. It pins the release --release names, else
the topology's, else the newest on stable, and fetches what the install needs into the
release store.

The layers create builds to are ` + layerNames(built) + `.

The machines are on the storage pool --pool names, which Virga uses and never changes.
Without --pool they are on Virga's own pool, virga, created the first time it's needed.
IncusOS needs Secure Boot, and create finds out which of Incus's UEFI firmwares has it
on this host. --secureboot takes the Secure Boot firmware and --secureboot=false the
generic one without finding out. Both settings are stored with the environment.

The environment is locked while create runs. A failed create leaves the environment
as the failure left it, for virga env delete <name> to remove.

Exit codes:
  0  the environment is at the layer, and runs
  1  the create, the install, a build or the start failed
  2  refused with nothing changed: a usage error, a layer this binary doesn't
     know, no virga remote, an environment of that name exists, a binary that
     can't tell what code it was built from, or a layer that needs your repository
     when it can't be staged`,
		Example: `  virga env create
  virga env create --layer clustered
  virga env create lab --release 202612151427
  virga env create --pool fast`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			if top == layer.Empty.Name() {
				return usage{errors.New("env create builds installed or a layer above it, since the machines of empty have no system to start")}
			}

			name := argOr(args, a.topology.Name)

			err := env.CheckName(name)
			if err != nil {
				return usage{err}
			}

			w := runtime.Want{Name: name, Settings: settings, Layer: top, New: true, Command: cmd.CommandPath(), FindSecureBoot: !cmd.Flags().Changed("secureboot")}

			return a.envCreate(cmd.Context(), w, version)
		}),
	}

	flags := cmd.Flags()
	flags.StringVar(&top, "layer", layer.Installed.Name(), "the layer to build to, one of "+layerNames(built))
	flags.StringVar(&version, "release", "", "the release to pin, else the topology's, else the newest on stable")
	flags.StringVar(&settings.Pool, "pool", "", "an existing storage pool for the machines, else Virga's own pool virga")
	flags.BoolVar(&settings.SecureBoot, "secureboot", false, "give the machines Incus's Secure Boot firmware, or with =false its generic one, else the one IncusOS boots on")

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
func (a *app) envCreate(ctx context.Context, w runtime.Want, version string) error {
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
		Short: "Build a layer of an environment again and leave it stopped there",
		Long: `Build a layer of an environment again, even when its snapshot's key still matches,
and leave the environment stopped at it.

rebuild restores the highest layer below whose key matches and builds every layer from
there up, each ending with the cluster stopped and its snapshot taken. The environment's
unfinished operation is abandoned, with a line saying so. Rebuilding empty, or any layer
once empty's key no longer matches, deletes the environment with every snapshot it has,
the named layers among them, and creates it again under its name, with a new id.

The layers this binary knows are ` + layerNames(a.knownLayers()) + `.

--release builds on another release: it pins the environment to it and builds from
installed up. The snapshots of the old release stay, for virga env snapshot prune to
delete.

The environment is locked while rebuild runs.

Exit codes:
  0  the layer is built, and the environment is stopped at it
  1  a build failed
  2  refused with nothing changed: a usage error, a layer this binary doesn't
     know, no virga remote, an environment that doesn't exist, is of another schema
     or is in use, a binary that can't tell what code it was built from, or a layer
     that needs your repository when it can't be staged`,
		Example: `  virga env rebuild clustered
  virga env rebuild clustered lab --release 202612151427`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			w := runtime.Want{Name: argOr(args[1:], a.topology.Name), Layer: args[0], Rebuild: true, Command: cmd.CommandPath()}

			return a.envRebuild(cmd.Context(), w, version)
		}),
	}

	cmd.Flags().StringVar(&version, "release", "", "the release to build on, else the environment's own")

	return cmd
}

// envRebuild builds w's layer again on the environment w names at the release version, and leaves it stopped and unlocked.
func (a *app) envRebuild(ctx context.Context, w runtime.Want, version string) error {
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
snapshots, its test LAN and its project. The storage pool stays.

delete takes the environment's lock first, so it refuses an environment another process
is using. A lock whose process on this host is gone is taken over, with a line saying
so. An environment that doesn't exist is already deleted.

The environment's unfinished operation is abandoned with it, with a line saying so,
since the cluster it worked on is gone. Its record stays readable.

Exit codes:
  0  the environment is gone
  1  the delete failed
  2  refused with nothing changed: a usage error, no virga remote, or the environment is in use`,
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
func unfinishedOn(h *substrate.Host, records *runtime.Records, name string) (*runtime.Record, error) {
	e, err := env.Open(h, name)
	if errors.Is(err, env.ErrSchema) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return records.Unfinished(runtime.ForEnv(e).ID)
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
		Short: "List the environments on the virga remote",
		Long: `List the environments on the virga remote by name: whether its machines run, the
release each is pinned to, its count of nodes, its test LAN, when it was created and
from which directory, and the process that holds its lock, - when it's free. It lists an
environment of another schema too, for virga env delete to remove.

A test leaves its cluster running, and one that runs takes the memory of all its nodes.
virga env stop powers it off. An environment that says no directory is of an older Virga.

` + columns.help() + `
json and yaml print every environment's whole record, whatever -c says.

Exit codes:
  0  listed
  1  the list failed
  2  refused: a usage error or no virga remote`,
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
		Short: "Show an environment as a document",
		Long: `Show an environment as a YAML document, or JSON with --format json: its id, schema,
release, the directory it was created from, the layer its machines run from, subnet, host
settings and lock, who last used its cluster since that layer was put there, the nodes a
fault destroyed, which virga env start leaves down, each node's address and MAC, and the
topology it was created from. The environment's client key is never shown, and its
certificate is left out.

Exit codes:
  0  shown
  1  the environment couldn't be read
  2  refused: a usage error, a format other than yaml and json, no virga remote,
     or an environment that doesn't exist or is of another schema`,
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
	cmd.Flags().Var(&f, "format", "the document's format, yaml or json")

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
		Short: "Remove an environment's lock, whoever holds it",
		Long: `Remove an environment's lock, whoever holds it, and say whose it was.

A command that finds the lock held refuses and says who holds it. A lock whose process
on this host is gone is taken over on its own, so unlock is for the others: a lock held
on another host, or one Virga can't read. Removing the lock of a process that is still
running lets a second process use the environment beside it.

Exit codes:
  0  the environment is unlocked
  1  the unlock failed
  2  refused with nothing changed: a usage error, no virga remote, or an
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
func (a *app) hostRun() (*substrate.Host, *runtime.Run, error) {
	h, err := substrate.Connect()
	if err != nil {
		return nil, nil, err
	}

	r, err := a.startRun(runtime.Options{})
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
func (a *app) lockedEnv(cmd *cobra.Command, name string, do func(r *runtime.Run, e *env.Env) error) error {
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
func (a *app) layersAt(r *runtime.Run, version string) runtime.Layers {
	// Built here and not in Run, since it runs go list.
	if a.code == nil {
		a.code = layer.NewHasher(a.dir)
	}

	return runtime.Layers{Known: a.layers, Topology: a.topology, Release: version, Store: runStore(r), Code: a.code, Staged: runtime.Staged(a.seam, a.dir)}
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
