package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// envKind is the kind of the events the env commands print of their own.
const envKind = "env"

func (a *app) envCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "env",
		Short: "Create, list, show and delete environments, the virtual clusters Virga tests on",
		Long: `Create, list, show and delete environments, the virtual clusters Virga tests on.

An environment is the Incus project virga-<name> on the Incus server of the virga
remote, with its machines, its test LAN and everything Virga knows about it as the
project's config keys. Its name is the topology's unless another is given. The env
commands take it as their argument, not --env.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga env create
  virga env list
  virga env delete ` + a.topology.Name,
		Args: cobra.NoArgs,
		RunE: help,
	}

	takesNoTarget(group, "An env command takes the environment's name as its argument, and works on the virga remote alone")
	group.AddCommand(a.envCreateCommand(), a.envDeleteCommand(), a.envListCommand(), a.envShowCommand(), a.envUnlockCommand())

	return group
}

func (a *app) envCreateCommand() *cobra.Command {
	var (
		want     string
		settings env.Settings
	)

	cmd := &cobra.Command{
		Use:   "create [name]",
		Short: "Create an environment and install its release on every node",
		Long: `Create an environment and install its release on every node.

create makes the environment's project, test LAN and machines, then installs IncusOS
on every node at once, and ends with the nodes running. It pins the release --release
names, else the topology's, else the newest on stable, and fetches what the install
needs into the release store.

The machines are on the storage pool --pool names, which Virga uses and never changes.
Without --pool they are on Virga's own pool, virga, created the first time it's needed.
--secureboot gives them Incus's Secure Boot firmware, for a host whose generic firmware
has no Secure Boot, as on Void Linux. Both settings are stored with the environment.

The environment is locked while create runs. A failed install leaves the environment
as the failure left it, for virga env delete <name> to remove.

Exit codes:
  0  the environment is installed
  1  the create or the install failed
  2  refused with nothing changed: a usage error, no virga remote, or an
     environment of that name exists`,
		Example: `  virga env create
  virga env create lab --release 202612151427
  virga env create --pool fast --secureboot`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.envCreate(cmd.Context(), argOr(args, a.topology.Name), want, settings)
		}),
	}

	flags := cmd.Flags()
	flags.StringVar(&want, "release", "", "the release to pin, else the topology's, else the newest on stable")
	flags.StringVar(&settings.Pool, "pool", "", "an existing storage pool for the machines, else Virga's own pool virga")
	flags.BoolVar(&settings.SecureBoot, "secureboot", false, "give the machines Incus's Secure Boot firmware")

	return cmd
}

// envCreate creates the environment with its lock, installs its release on every node and unlocks it.
func (a *app) envCreate(ctx context.Context, name, want string, settings env.Settings) error {
	h, r, err := a.hostRun()
	if err != nil {
		return err
	}

	// Before EnsurePool below, so a name that's taken creates no pool. env.Create checks it again.
	exists, err := env.Exists(h, name)
	if err != nil {
		return err
	}

	if exists {
		return refusal{fmt.Errorf("environment %s already exists. Delete it with virga env delete %s, or give another name", name, name)}
	}

	releases := store()
	releases.Client = &http.Client{Transport: r.Transport(http.DefaultTransport)}

	version, err := releases.Resolve(ctx, cmp.Or(want, a.topology.Release))
	if err != nil {
		return err
	}

	pool, created, err := h.EnsurePool(settings.Pool)
	if err != nil {
		return err
	}

	if created {
		a.say(envKind, "created the storage pool "+pool+", which every environment shares")
	}

	settings.Pool = pool

	e, err := env.Create(h, env.Spec{Name: name, Topology: a.topology, Release: version, Settings: settings, Command: "virga env create"})
	if err != nil {
		return err
	}

	err = install.Nodes(ctx, e, install.Options{Store: releases, Log: r.Lines("install"), Wrap: r.Transport})
	unlockErr := e.Unlock()

	if err != nil {
		return errors.Join(fmt.Errorf("%w. Environment %s is left as the failure left it, virga env delete %s removes it", err, name, name), unlockErr)
	}

	if unlockErr != nil {
		return unlockErr
	}

	a.say(envKind, fmt.Sprintf("environment %s is installed at %s", name, version))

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
	{'r', "RELEASE", func(s env.Summary) string { return s.Release }},
	{'N', "NODES", func(s env.Summary) string { return strconv.Itoa(s.Nodes) }},
	{'s', "SUBNET", func(s env.Summary) string { return s.Subnet }},
	{'l', "LOCK", func(s env.Summary) string { return lockText(s.Holder) }},
}

func (a *app) envListCommand() *cobra.Command {
	columns := newColumns(envColumns...)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the environments on the virga remote",
		Long: `List the environments on the virga remote by name: the release each is pinned to,
its count of nodes, its test LAN and the process that holds its lock, - when it's free.
It lists an environment of another schema too, for virga env delete to remove.

` + columns.help() + `
json and yaml print every environment's whole record, whatever -c says.

Exit codes:
  0  listed
  1  the list failed
  2  refused: a usage error or no virga remote`,
		Example: `  virga env list
  virga env list -c nl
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
release, subnet, host settings and lock, each node's address and MAC, and the topology
it was created from. The environment's client key is never shown, and its certificate
is left out.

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

			return render(a.stdout, f, nil, nil, envDocumentOf(e))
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
	Subnet     netip.Prefix       `json:"subnet"`
	Pool       string             `json:"pool"`
	SecureBoot bool               `json:"secureboot"`
	Lock       *env.Holder        `json:"lock"`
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
func envDocumentOf(e *env.Env) envDocument {
	nodes := make([]nodeDocument, 0, len(e.Topology.Nodes))
	for _, n := range e.Topology.Nodes {
		nodes = append(nodes, nodeDocument{Name: n.Name, Address: e.NodeAddress(n.Name).Addr(), MAC: e.MAC(n.Name)})
	}

	return envDocument{
		Name:       e.Name,
		ID:         e.ID,
		Schema:     env.Schema,
		Release:    e.Release,
		Subnet:     e.Subnet,
		Pool:       e.Settings.Pool,
		SecureBoot: e.Settings.SecureBoot,
		Lock:       e.Holder,
		Nodes:      nodes,
		Topology:   e.Topology,
	}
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

	r, err := a.startRun(nil, nil)
	if err != nil {
		return nil, nil, err
	}

	err = trace(h, r)
	if err != nil {
		return nil, nil, err
	}

	return h, r, nil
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
