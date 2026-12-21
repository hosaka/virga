package cli

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"

	"hosaka.cc/virga/release"
	"hosaka.cc/virga/runtime"
)

// releaseKind is the kind of the events the release commands print of their own.
const releaseKind = "release"

// store is the user's release store.
func store() *release.Store {
	return &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}
}

// runStore is the user's release store with r's request log, without one when r is nil.
func runStore(r *runtime.Run) *release.Store {
	s := store()
	if r != nil {
		s.Client = &http.Client{Transport: r.Transport(http.DefaultTransport)}
	}

	return s
}

func (a *app) releaseCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "release",
		Short: "List, fetch and delete the IncusOS releases in the release store",
		Long: `List, fetch and delete the IncusOS releases in the release store.

The store keeps a directory per release under $XDG_CACHE_HOME/virga/releases, or
~/.cache/virga/releases: the newest signed index that lists the release, and the
files environments have needed, each checked against its sha256. A release upstream
has pruned stays usable for as long as its directory is in the store.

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
		Long: `List the releases in the store, newest first: the channels the stored index lists
each on, whether its install ISO is in the store, and the size of its directory.

` + columns.help() + `
json and yaml print every release's whole record, whatever -c says.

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
		Short: "Fetch a release's index and install ISO into the store",
		Long: `Fetch what creating an environment needs first into the store: the release's signed
index and its install ISO for this machine's architecture, decompressed. Without a
version it fetches the newest release on stable. A file already in the store isn't
downloaded again, and the release's other files come from upstream the first time a
node asks for them.

Exit codes:
  0  the release is in the store
  1  the fetch failed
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
		Long: `Delete a release's directory from the store. An environment pinned to it fetches it
again when it needs it, for as long as upstream lists it.

Exit codes:
  0  the release is deleted
  1  the release isn't in the store, or the delete failed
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
