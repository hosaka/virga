package centrals

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclparse"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/release"
)

// environmentFile is the root's file with the centrals' addresses, as the seam manifest names it.
const environmentFile = "environment.auto.tfvars"

// The ports of OVN's databases.
const (
	northboundPort = 6641
	southboundPort = 6642
)

// installDeadline bounds the install in one central, most of which is downloads.
const installDeadline = 10 * time.Minute

// stderrTail is how many of its last stderr lines a failed install gives.
const stderrTail = 20

//go:embed install.sh
var installScript string

// execute runs command in an instance and is its exit code. Tests set it.
var execute = inInstance

// hostVersion is the version of ovn-host, which has the members' ovn-controller, in a release's OS image. Tests set it.
var hostVersion = inImage

// hostSeries matches the version of ovn-host and takes its series.
var hostSeries = regexp.MustCompile(`^1:([0-9]+\.[0-9]+)\.`)

// central is one of OVN's centrals.
type central struct {
	instance string // as main.tf names it
	args     []string
}

// installStep installs OVN in every central, at the series of the oldest release a member runs.
func installStep(c *model.Cluster) plan.Step {
	return plan.Step{
		Name: "install OVN's centrals",
		Say:  "install ovn-central from pkgs.zabbly.com in the instances ovn-central-1 to ovn-central-3, with install.sh, at the series of OVN that the members run",
		Do: func(ctx context.Context, a *plan.Action) error {
			now := cmp.Or(a.Target.Earlier, c)

			// The members use the databases once the key is set, so from then on two centrals have to be up.
			inUse := ovn.From(now).Connection != ""

			all, err := centralsOf(ctx, a, now, inUse)
			if err != nil {
				return plan.Unsent(err)
			}

			if inUse {
				return plan.Final(installInTurn(ctx, a, now, all))
			}

			return plan.Final(installAtOnce(ctx, a, now, all))
		},
	}
}

// centralsOf are the centrals with what install.sh gets in each. While the databases aren't in use the first is told of no other, and creates them.
func centralsOf(ctx context.Context, a *plan.Action, c *model.Cluster, inUse bool) ([]central, error) {
	series, err := membersSeries(ctx, a, c)
	if err != nil {
		return nil, err
	}

	hosts, err := addresses(ctx, a)
	if err != nil {
		return nil, err
	}

	all := make([]central, 0, len(hosts))

	for i, host := range hosts {
		join := hosts[0]

		switch {
		case i == 0 && inUse:
			join = hosts[1]
		case i == 0:
			join = ""
		}

		all = append(all, central{
			instance: fmt.Sprintf("ovn-central-%d", i+1),
			args:     []string{series, host, join, connection(hosts, northboundPort), connection(hosts, southboundPort)},
		})
	}

	return all, nil
}

// membersSeries is the series of OVN, "26.09", in the oldest release a member of c runs, since ovn-northd may not be newer than any member's ovn-controller.
func membersSeries(ctx context.Context, a *plan.Action, c *model.Cluster) (string, error) {
	members, err := c.MemberNames()
	if err != nil {
		return "", err
	}

	var releases []string

	for _, member := range members {
		runs := incusos.From(c).Nodes[member].Release
		if runs == "" {
			return "", fmt.Errorf("the release %s runs isn't known, so neither is which OVN the centrals may have", member)
		}

		releases = append(releases, runs)
	}

	oldest := slices.Min(releases)

	version, err := hostVersion(ctx, a, oldest)
	if err != nil {
		return "", err
	}

	match := hostSeries.FindStringSubmatch(version)
	if match == nil {
		return "", fmt.Errorf("release %s has ovn-host %q, and its series is read from one such as 1:26.09.0-1", oldest, version)
	}

	return match[1], nil
}

// inImage reads the version of ovn-host from the manifest of the release's OS image.
func inImage(ctx context.Context, a *plan.Action, version string) (string, error) {
	client := &http.Client{}
	if a.Target.Wrap != nil {
		client.Transport = a.Target.Wrap(http.DefaultTransport)
	}

	store := &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream, Client: client}

	_, err := store.Ensure(ctx, version)
	if err != nil {
		return "", err
	}

	return store.Package(ctx, version, "ovn-host")
}

// addresses are the centrals' three addresses, in the order of their names, as the staged copy's environment file has them.
func addresses(ctx context.Context, a *plan.Action) (hosts []string, err error) {
	w, err := a.Workspace(ctx)
	if err != nil {
		return nil, err
	}

	defer func() { err = errors.Join(err, w.Close()) }()

	file, diags := hclparse.NewParser().ParseHCLFile(filepath.Join(w.Root, environmentFile))
	if diags.HasErrors() {
		return nil, diags
	}

	var environment struct {
		Addresses []string `hcl:"ovn_central_addresses"`
		Rest      hcl.Body `hcl:",remain"`
	}

	diags = gohcl.DecodeBody(file.Body, nil, &environment)
	if diags.HasErrors() {
		return nil, diags
	}

	if len(environment.Addresses) != 3 {
		return nil, fmt.Errorf("%s has %d addresses in ovn_central_addresses, and OVN has three centrals here", environmentFile, len(environment.Addresses))
	}

	return environment.Addresses, nil
}

// southboundOf is OVN's southbound database, for the members' OVN services.
func southboundOf(ctx context.Context, a *plan.Action) (string, error) {
	hosts, err := addresses(ctx, a)
	if err != nil {
		return "", err
	}

	return connection(hosts, southboundPort), nil
}

// connection is how OVN's clients take a database at port of every host, "tcp:10.0.0.101:6642,tcp:10.0.0.102:6642".
func connection(hosts []string, port int) string {
	each := make([]string, 0, len(hosts))
	for _, host := range hosts {
		each = append(each, fmt.Sprintf("tcp:%s:%d", host, port))
	}

	return strings.Join(each, ",")
}

// installAtOnce installs OVN in all of the centrals side by side, since those that join wait for the one that creates the databases.
func installAtOnce(ctx context.Context, a *plan.Action, c *model.Cluster, all []central) error {
	var wg sync.WaitGroup

	errs := make([]error, len(all))

	for i, one := range all {
		wg.Go(func() { errs[i] = install(ctx, a, c, one) })
	}

	wg.Wait()

	return errors.Join(errs...)
}

// installInTurn installs OVN in one central after the other and stops at the first that fails. Those that aren't up come first, so none that works is touched while another is out.
func installInTurn(ctx context.Context, a *plan.Action, c *model.Cluster, all []central) error {
	var out, up []central

	for _, one := range all {
		// Without arguments install.sh says by its exit code whether the central is up.
		code, err := execute(ctx, a, c, one.instance, script(), io.Discard, io.Discard)

		switch {
		case err != nil:
			return fmt.Errorf("install.sh in %s: %w", one.instance, err)
		case code == 0:
			up = append(up, one)
		default:
			out = append(out, one)
		}
	}

	for _, one := range slices.Concat(out, up) {
		err := install(ctx, a, c, one)
		if err != nil {
			return err
		}
	}

	return nil
}

// script is the command that runs install.sh with args in an instance.
func script(args ...string) []string {
	return append([]string{"sh", "-c", installScript, "install.sh"}, args...)
}

// install runs install.sh in the central's instance, which ends once the central is up. Its output goes to the run's log.
func install(ctx context.Context, a *plan.Action, c *model.Cluster, one central) error {
	ctx, cancel := context.WithTimeout(ctx, installDeadline)
	defer cancel()

	stdout, stderr := &lines{prefix: one.instance + " stdout: ", log: a.Log}, &lines{prefix: one.instance + " stderr: ", log: a.Log}

	code, err := execute(ctx, a, c, one.instance, script(one.args...), stdout, stderr)

	switch {
	case err == nil && code == 0:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("install.sh in %s didn't end within %s. Its stderr ended with: %s", one.instance, installDeadline, stderr.tail())
	case err != nil:
		return fmt.Errorf("install.sh in %s: %w", one.instance, err)
	default:
		return fmt.Errorf("install.sh in %s exited with %d. Its stderr ended with: %s", one.instance, code, stderr.tail())
	}
}

// inInstance runs command in the instance through the cluster's API.
func inInstance(ctx context.Context, a *plan.Action, c *model.Cluster, instance string, command []string, stdout, stderr io.Writer) (int, error) {
	srv, err := a.Target.Cluster(ctx, c)
	if err != nil {
		return 0, err
	}

	return cluster.Exec(ctx, srv, instance, command, stdout, stderr)
}

// lines logs each line written to it and keeps the last ones.
type lines struct {
	prefix string
	log    func(lines ...string)

	mu      sync.Mutex
	partial string
	last    []string
}

// Write logs the lines that p completes.
func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	complete := strings.Split(l.partial+string(p), "\n")
	l.partial = complete[len(complete)-1]

	for _, line := range complete[:len(complete)-1] {
		l.log(l.prefix + line)
		l.last = append(l.last, line)
	}

	l.last = l.last[max(0, len(l.last)-stderrTail):]

	return len(p), nil
}

// tail is the last lines written, one that no newline ended included.
func (l *lines) tail() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	last := slices.Clone(l.last)
	if l.partial != "" {
		last = append(last, l.partial)
	}

	return strings.TrimSpace(strings.Join(last[max(0, len(last)-stderrTail):], "\n"))
}
