// Command ci does the chores of a CI run around the system tests: it checks the runner, deletes what an earlier run left, and says, records and summarizes what the run takes.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/test/pick"
)

// errRefused marks a command that refused with nothing changed.
var errRefused = errors.New("refused, nothing is changed")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := root().ExecuteContext(ctx)

	stop()

	os.Exit(exitCode(err))
}

// exitCode is 0 for a command that is done, 2 for one that refused and 1 for one that failed.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errRefused):
		return 2
	default:
		return 1
	}
}

func root() *cobra.Command {
	var (
		skipPassed bool
		events     string
	)

	cmd := &cobra.Command{
		Use:   "ci",
		Short: "The chores of a CI run around the system tests",
		Long: `The chores of a CI run around the system tests, docs/TESTING.md.

The commands read VIRGA_CHANNEL and VIRGA_RELEASE as the system tests do: the release
under test is the one VIRGA_RELEASE names, else the newest on VIRGA_CHANNEL, else the
newest stable. Each exits 0 when it is done and 1 when it failed, with the failure on
stderr. clean and passed exit 2 when they refuse, with nothing changed.`,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}

	takenCmd := &cobra.Command{
		Use:   "taken",
		Short: "Print the releases the run takes, as lines for $GITHUB_OUTPUT",
		Long: `Print the releases the run takes as four lines for $GITHUB_OUTPUT: channel, release,
older, the newest stable release older than the one under test, and skip.

skip is true only with --skip-passed, when the file passed-<channel> beside the
release store names the release under test as the build that passed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return taken(cmd.Context(), store(), os.Getenv("VIRGA_RELEASE"), skipPassed, cmd.OutOrStdout())
		},
	}

	takenCmd.Flags().BoolVar(&skipPassed, "skip-passed", false, "say skip=true for a release that has passed, as a scheduled run asks")

	logCmd := &cobra.Command{
		Use:   "log --events <file>",
		Short: "Print the events of go test -json as lines, and keep them",
		Long: `Print the events of go test -json, read from stdin, as the lines the tests print, each
behind its package, and keep the events as they came in the file --events names, whose
directory log makes. Each package's lines are kept in a file of its own too, in the
directory named like the events file without .json. After them it names the tests that
failed or didn't finish, a line each, and on the last line the events file.

log reads to the end of its input, through an interrupt too, so it prints what the tests
still say after Ctrl-C. It exits 0 whatever the tests did, and 1 when it couldn't keep
the events or a package's lines.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return keepEvents(events, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}

	logCmd.Flags().StringVar(&events, "events", "", "the file the events are kept in")
	_ = logCmd.MarkFlagRequired("events")

	cmd.AddCommand(
		logCmd,
		&cobra.Command{
			Use:   "check",
			Short: "Check that this machine can run the system tests",
			Long: `Check that this machine can run the system tests: /dev/kvm opens for reading and
writing, and the Incus server of the virga remote answers.`,
			Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				return check()
			},
		},
		&cobra.Command{
			Use:   "clean",
			Short: "Delete every environment on the virga remote, on a runner alone",
			Long: `Delete every environment on the virga remote, whoever holds its lock, the system
tests' state directory, virga-system under the temporary directory, with the events of
earlier runs in it, and the images a media test left beside the release store.

clean is for a runner, where every environment is one an earlier run left. It refuses
with exit code 2 unless VIRGA_CI_CLEAN is 1, which the CI action sets for it. Never set
it on a machine someone keeps environments on: clean deletes them all and asks nothing.`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return clean(cmd.OutOrStdout())
			},
		},
		takenCmd,
		&cobra.Command{
			Use:   "passed",
			Short: "Prune the release store after a run that passed, and record its release",
			Long: `Delete from the release store the releases of the run's channel that the tests no
longer take, the ones older than those the run took, then write the release under test
to the file passed-<channel> beside the store, unless the file names a newer release.

A stable release goes by a rule of its own on a run of another channel. The run keeps
the one it took as its older release and the stored one before it, deletes the stable
releases older than those, and deletes none newer than the one it took.

passed is for a runner, whose release store the runs alone fill. It refuses with exit
code 2 unless VIRGA_CI_PASSED is 1, which the CI action sets for it.`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return passed(cmd.Context(), store(), os.Getenv("VIRGA_RELEASE"), cmd.OutOrStdout())
			},
		},
		&cobra.Command{
			Use:   "summary [<file>]",
			Short: "Print a run's summary in markdown",
			Long: `Print a run's summary in markdown: the release under test, its channel, the older
stable release, the commit GITHUB_SHA names, and the host's Incus, QEMU and firmware
versions.

The firmware's version is what the command in VIRGA_FIRMWARE_COMMAND prints. A version
that can't be read is unknown.

With the events log kept of a run, it then says how many environments VIRGA_SYSTEM_ENVS
let the tests use at once, when the run ran, what its tests did and how long each package
took. Without a file, or with one that doesn't exist, it says so on stderr.`,
			Args: cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				err := summarize(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
				if err != nil {
					return err
				}

				var file string
				if len(args) != 0 {
					file = args[0]
				}

				return appendRun(file, cmd.OutOrStdout(), cmd.ErrOrStderr())
			},
		},
	)

	return cmd
}

// store is the user's release store on the run's channel, as the system tests open it.
func store() *release.Store {
	return &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream, Channel: os.Getenv("VIRGA_CHANNEL")}
}

// check fails unless /dev/kvm opens for reading and writing and the virga remote answers.
func check() error {
	var errs []error

	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		errs = append(errs, err)
	} else {
		kvm.Close()
	}

	_, err = substrate.Connect()
	if err != nil {
		errs = append(errs, err)
	}

	if len(errs) != 0 {
		errs = append(errs, errors.New("this runner isn't set up for the system tests, see docs/TESTING.md"))
	}

	return errors.Join(errs...)
}

// clean deletes every environment on the virga remote, whoever holds its lock, then the system tests' state directory and leftover images. It refuses unless VIRGA_CI_CLEAN is true.
func clean(w io.Writer) error {
	allowed, _ := strconv.ParseBool(os.Getenv("VIRGA_CI_CLEAN"))
	if !allowed {
		return fmt.Errorf("%w: clean deletes every environment on the virga remote, the system tests' state directory and their leftover images, and runs only with VIRGA_CI_CLEAN=1, which a CI run sets", errRefused)
	}

	h, err := substrate.Connect()
	if err != nil {
		return err
	}

	list, err := env.List(h)
	if err != nil {
		return err
	}

	var errs []error

	for _, e := range list {
		_, err := env.ForceUnlock(h, e.Name)
		if err == nil {
			_, err = env.Delete(h, e.Name)
		}

		if err != nil {
			errs = append(errs, fmt.Errorf("environment %s: %w", e.Name, err))

			continue
		}

		_, _ = fmt.Fprintf(w, "environment %s is deleted\n", e.Name)
	}

	errs = append(errs, os.RemoveAll(filepath.Join(os.TempDir(), "virga-system")))

	// A media test keeps its image beside the release store, where a killed run leaves it.
	images, err := filepath.Glob(filepath.Join(filepath.Dir(release.DefaultDir()), "test-media-*"))
	errs = append(errs, err)

	for _, image := range images {
		err := os.RemoveAll(image)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		_, _ = fmt.Fprintf(w, "%s is deleted\n", image)
	}

	return errors.Join(errs...)
}

// summarize prints the run's summary, with the cause of each version it couldn't read on stderr.
func summarize(ctx context.Context, stdout, stderr io.Writer) error {
	r, err := pick.For(ctx, store(), os.Getenv("VIRGA_RELEASE"))
	if err != nil {
		return err
	}

	server, err := hostServer()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "the host's Incus and QEMU versions: %v\n", err)
	}

	firmware, err := firmwareVersion(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "the host's firmware version, from VIRGA_FIRMWARE_COMMAND: %v\n", err)
	}

	_, err = io.WriteString(stdout, summary(r, os.Getenv("GITHUB_SHA"), server, firmware))

	return err
}

// hostServer reads the virga remote's server, which names its own version and its drivers'.
func hostServer() (*api.Server, error) {
	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		return nil, err
	}

	remote, err := conf.GetInstanceServer(substrate.Remote)
	if err != nil {
		return nil, err
	}

	server, _, err := remote.GetServer()

	return server, err
}

// firmwareVersion is what the command in VIRGA_FIRMWARE_COMMAND prints, "" when the variable is unset.
func firmwareVersion(ctx context.Context) (string, error) {
	command := os.Getenv("VIRGA_FIRMWARE_COMMAND")
	if command == "" {
		return "", nil
	}

	out, err := exec.CommandContext(ctx, "sh", "-c", command).Output()
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(out)), nil
}
