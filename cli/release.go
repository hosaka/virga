package cli

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/release"
)

// releaseKind is the kind of the events the release commands print of their own.
const releaseKind = "release"

// store is the user's release store.
func store() *release.Store {
	return &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}
}

// runStore is the user's release store with r's request log, without one when r is nil.
func runStore(r *engine.Run) *release.Store {
	s := store()
	if r != nil {
		s.Client = &http.Client{Transport: r.Transport(http.DefaultTransport)}
	}

	return s
}

func (a *app) releaseCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "release",
		Short: "List, fetch and delete the IncusOS releases on this machine",
		Long: `List, fetch and delete the IncusOS releases on this machine. Virga keeps the releases
that it installs in environments in a directory, called the release store.

The store has a directory for each release, in virga/releases under $XDG_CACHE_HOME, or
under ~/.cache if that is unset. It holds the files that environments needed, each
checked against its SHA-256, and the newest signed index that lists the release.

The IncusOS project deletes old releases from its server. A release in the store can
still be used after that.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga release list
  virga release fetch`,
		Args: cobra.NoArgs,
		RunE: help,
	}

	takesNoTarget(group, "A release command works on the release store alone")
	group.AddCommand(a.releaseListCommand(), a.releaseFetchCommand(), a.releaseDeleteCommand())

	return group
}

// releaseColumns are release list's columns.
var releaseColumns = []column[release.Stored]{
	{'v', "VERSION", func(r release.Stored) string { return r.Version }},
	{'c', "CHANNELS", func(r release.Stored) string { return orDash(strings.Join(r.Channels, ", ")) }},
	{'i', "ISO", func(r release.Stored) string { return yesNo(r.ISO) }},
	{'s', "SIZE", func(r release.Stored) string { return units.GetByteSizeStringIEC(r.Bytes, 2) }},
}

func (a *app) releaseListCommand() *cobra.Command {
	columns := newColumns(releaseColumns...)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the releases in the store",
		Long: `List the releases in the store, the newest first.

` + columns.help() + `
CHANNELS are the channels that have the release, by the index in the store. ISO says
whether the installation ISO is in the store. SIZE is the size of the release's
directory.

json and yaml print everything about every release, whatever -c says.

Exit codes:
  0  listed
  1  the store couldn't be read
  2  a usage error`,
		Example: `  virga release list
  virga release list -c v --format csv`,
		Args: cobra.NoArgs,
		RunE: a.runs(func(*cobra.Command, []string) error {
			list, err := store().List()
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

func (a *app) releaseFetchCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "fetch [version]",
		Short: "Download a release into the store",
		Long: `Download a release into the store: its signed index, and its installation ISO for the
architecture of this machine, decompressed. Without a version, Virga downloads the
newest release on the channel stable.

You don't have to do this first, because virga env create downloads what it needs. A
file that is in the store already isn't downloaded again. The other files of the release
are downloaded when a node asks for them for the first time.

Exit codes:
  0  the release is in the store
  1  the download failed
  2  a usage error`,
		Example: `  virga release fetch
  virga release fetch 202612151427`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			s := store()

			version, err := s.Resolve(cmd.Context(), argOr(args, ""))
			if err != nil {
				return err
			}

			_, err = s.Ensure(cmd.Context(), version)
			if err != nil {
				return err
			}

			iso, err := s.ISO(cmd.Context(), version)
			if err != nil {
				return err
			}

			a.say(releaseKind, fmt.Sprintf("release %s is in the store, its install ISO at %s", version, iso))

			return nil
		}),
	}
}

func (a *app) releaseDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <version>",
		Short: "Delete a release from the store",
		Long: `Delete a release from the store. If an environment needs the release later, Virga
downloads it again, for as long as the server of the IncusOS project has it.

Exit codes:
  0  the release is deleted
  1  the release isn't in the store, or it couldn't be deleted
  2  a usage error`,
		Example: `  virga release delete 202612151427`,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			err := store().Delete(args[0])
			if err != nil {
				return err
			}

			a.say(releaseKind, fmt.Sprintf("release %s is deleted from the store", args[0]))

			return nil
		}),
	}
}

// orDash is s, or "-" when it's empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}

	return "no"
}
