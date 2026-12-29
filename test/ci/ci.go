package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/test/pick"
)

// versionPattern is a release version, a timestamp such as 202612212004.
var versionPattern = regexp.MustCompile(`^[0-9]+$`)

// passedFile is where a channel's build that passed is kept, beside the user's release store.
func passedFile(channel string) string {
	return filepath.Join(filepath.Dir(release.DefaultDir()), "passed-"+channel)
}

// recorded is the version file holds, "" when it holds none.
func recorded(file string) string {
	content, _ := os.ReadFile(file)

	version := strings.TrimSpace(string(content))
	if !versionPattern.MatchString(version) {
		return ""
	}

	return version
}

// skips tells whether file names version as the build that passed.
func skips(file, version string) bool {
	return version != "" && recorded(file) == version
}

// taken prints what the run takes as the lines $GITHUB_OUTPUT holds, and with skipPassed whether its release has passed.
func taken(ctx context.Context, s *release.Store, want string, skipPassed bool, w io.Writer) error {
	r, err := pick.For(ctx, s, want)
	if err != nil {
		return err
	}

	skip := skipPassed && skips(passedFile(r.Channel), r.Release)

	_, err = fmt.Fprintf(w, "channel=%s\nrelease=%s\nolder=%s\nskip=%t\n", r.Channel, r.Release, r.Older, skip)

	return err
}

// passed deletes the stored releases the run's tests no longer take, then keeps its release as the one that passed on its channel unless a newer one is kept. It refuses unless VIRGA_CI_PASSED is true.
func passed(ctx context.Context, s *release.Store, want string, w io.Writer) error {
	allowed, _ := strconv.ParseBool(os.Getenv("VIRGA_CI_PASSED"))
	if !allowed {
		return fmt.Errorf("%w: passed deletes from the release store the releases the run's tests no longer take and writes passed-<channel> beside it, and runs only with VIRGA_CI_PASSED=1, which a CI run sets", errRefused)
	}

	r, err := pick.For(ctx, s, want)
	if err != nil {
		return err
	}

	stored, err := s.List()
	if err != nil {
		return err
	}

	for _, version := range pick.Prune(stored, r) {
		err := s.Delete(version)
		if err != nil {
			return err
		}

		_, err = fmt.Fprintf(w, "release %s is deleted from the store\n", version)
		if err != nil {
			return err
		}
	}

	file := passedFile(r.Channel)

	// Versions are timestamps of one length, so they sort as text.
	newer := recorded(file)
	if newer > r.Release {
		_, err = fmt.Fprintf(w, "%s keeps %s, a newer release than %s\n", file, newer, r.Release)

		return err
	}

	return os.WriteFile(file, []byte(r.Release+"\n"), 0o644)
}

// summary is a run in markdown: what it tested, Virga's commit and the host's versions, unknown for one that couldn't be read.
func summary(r pick.Run, commit string, server *api.Server, firmware string) string {
	var incusVersion, qemu string

	if server != nil {
		incusVersion = server.Environment.ServerVersion
		qemu = qemuVersion(server.Environment)
	}

	lines := []string{
		"- Release: " + r.Release,
		"- Channel: " + r.Channel,
		"- Older stable release: " + cmp.Or(r.Older, "none"),
		"- Commit: " + cmp.Or(commit, "unknown"),
		"- Incus: " + cmp.Or(incusVersion, "unknown"),
		"- QEMU: " + cmp.Or(qemu, "unknown"),
		"- Firmware: " + cmp.Or(firmware, "unknown"),
	}

	return "### System tests\n\n" + strings.Join(lines, "\n") + "\n"
}

// qemuVersion is QEMU's among the versions of the server's drivers, which it lists as "lxc | qemu" and "7.0.0 | 11.1.3".
func qemuVersion(e api.ServerEnvironment) string {
	versions := strings.Split(e.DriverVersion, " | ")

	i := slices.Index(strings.Split(e.Driver, " | "), "qemu")
	if i < 0 || i >= len(versions) {
		return ""
	}

	return versions[i]
}
