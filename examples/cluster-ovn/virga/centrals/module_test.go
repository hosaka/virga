package centrals

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

const (
	older = "202612192303"
	newer = "202612240411"

	northbound = "tcp:10.0.0.101:6641,tcp:10.0.0.102:6641,tcp:10.0.0.103:6641"
	southbound = "tcp:10.0.0.101:6642,tcp:10.0.0.102:6642,tcp:10.0.0.103:6642"
)

// instances are the centrals' as main.tf names them.
var instances = []string{"ovn-central-1", "ovn-central-2", "ovn-central-3"}

// running is a cluster of node-1 to node-3, each on its release of releases, whose network.ovn.northbound_connection is connection.
func running(connection string, releases ...string) *model.Cluster {
	c := model.New()
	c.Server = &model.Server{Config: map[string]string{}}
	nodes := map[string]incusos.Node{}

	for i, release := range releases {
		name := fmt.Sprintf("node-%d", i+1)
		c.Members[name] = model.Member{Status: model.Online}
		nodes[name] = incusos.Node{Release: release}
	}

	c.SetPart("incusos", &incusos.State{Virtual: true, Nodes: nodes})
	c.SetPart("ovn", &ovn.State{Connection: connection})

	return c
}

// setup is the plan of a setup on c.
func setup(t *testing.T, c *model.Cluster) *plan.Plan {
	t.Helper()

	p := plan.New(nil)
	Setup.With(SetupArgs{}).Plan(p, c)

	err := p.Validate()
	if err != nil {
		t.Fatal(err)
	}

	return p
}

// runInstall runs the step that installs the centrals, of a setup on c, with a.
func runInstall(t *testing.T, c *model.Cluster, a *plan.Action) error {
	t.Helper()

	entries := setup(t, c).Entries()

	at := slices.IndexFunc(entries, func(e plan.Entry) bool { return e.Name() == "install OVN's centrals" })
	if at < 0 {
		t.Fatal("the setup has no step that installs OVN's centrals")
	}

	return entries[at].Step.Do(t.Context(), a)
}

// action is what a step works with, on a staged copy whose environment file has the content given.
func action(t *testing.T, environment string) *plan.Action {
	t.Helper()

	root := t.TempDir()

	err := os.WriteFile(filepath.Join(root, environmentFile), []byte(environment), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	return &plan.Action{
		Target: &module.Target{},
		Say:    func(string) {},
		Log:    func(...string) {},
		Workspace: func(context.Context) (*seam.Workspace, error) {
			return seam.NewWorkspace(root, root, t.TempDir(), nil, seam.Facts{}, nil), nil
		},
	}
}

// three is an environment file with the addresses of three centrals.
const three = `members = ["node-1"]
ovn_central_addresses = ["10.0.0.101", "10.0.0.102", "10.0.0.103"]
`

// setVersions has each release's OS image bring ovn-host at the version given for it, until the test ends.
func setVersions(t *testing.T, versions map[string]string) {
	t.Helper()

	saved := hostVersion

	t.Cleanup(func() { hostVersion = saved })

	hostVersion = func(_ context.Context, _ *plan.Action, release string) (string, error) {
		version, ok := versions[release]
		if !ok {
			return "", fmt.Errorf("release %s was asked for", release)
		}

		return version, nil
	}
}

// centrals stand in for the instances: they answer install.sh and note how it ran.
type centrals struct {
	down   []string                                                   // whose databases aren't up until install.sh ran there
	script func(instance string, args []string, stderr io.Writer) int // install.sh's exit code, nil for 0

	mu   sync.Mutex
	ran  []string            // the instances install.sh ran in, as it began
	args map[string][]string // what it got there
	now  int                 // how many run it
	most int                 // how many ran it at once
}

// stand has the step run its commands in c until the test ends.
func (c *centrals) stand(t *testing.T) *centrals {
	t.Helper()

	c.args = map[string][]string{}
	saved := execute

	t.Cleanup(func() { execute = saved })

	execute = func(_ context.Context, _ *plan.Action, _ *model.Cluster, instance string, command []string, _, stderr io.Writer) (int, error) {
		if !slices.Equal(command[:min(4, len(command))], []string{"sh", "-c", installScript, "install.sh"}) {
			t.Errorf("%s was given the command %q, want install.sh", instance, command)

			return 1, nil
		}

		args := command[4:]
		if len(args) == 0 {
			return c.up(instance), nil
		}

		c.begin(instance, args)
		defer c.end()

		if c.script == nil {
			return 0, nil
		}

		return c.script(instance, args, stderr), nil
	}

	return c
}

// up is the exit code of install.sh without arguments, which says whether the central is up.
func (c *centrals) up(instance string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	if slices.Contains(c.down, instance) && !slices.Contains(c.ran, instance) {
		return 1
	}

	return 0
}

func (c *centrals) begin(instance string, args []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ran = append(c.ran, instance)
	c.args[instance] = args
	c.now++
	c.most = max(c.most, c.now)
}

func (c *centrals) end() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now--
}

func TestSetupPlan(t *testing.T) {
	p := setup(t, running("", newer, newer, newer))

	names := func(checks []model.NamedCheck) (names []string) {
		for _, c := range checks {
			names = append(names, c.Name)
		}

		return names
	}

	var entries []string
	for _, e := range p.Entries() {
		entries = append(entries, e.Name())
	}

	for _, list := range []struct {
		what      string
		got, want []string
	}{
		{"gates", names(p.Gates()), []string{"the cluster is healthy", "tofu runs on an environment", "tofu is installed"}},
		{"entries", entries, []string{
			"tofu apply -target=incus_instance.ovn_central",
			"install OVN's centrals",
			"enable node-1's OVN service", "enable node-2's OVN service", "enable node-3's OVN service",
			"tofu apply",
		}},
		{"postconditions", names(p.Posts()), []string{"OVN is complete", "every member is a chassis", "every OVN network has started"}},
	} {
		if !slices.Equal(list.got, list.want) {
			t.Errorf("the %s are %q, want %q", list.what, list.got, list.want)
		}
	}
}

func TestOnlyAFirstSetupCreatesTheDatabases(t *testing.T) {
	setVersions(t, map[string]string{newer: "1:26.09.0-amd64-debian13-202609211807"})

	for name, tc := range map[string]struct {
		connection string
		joins      []string // by central, "" for the one that creates the databases
	}{
		"the key is unset": {"", []string{"", "10.0.0.101", "10.0.0.101"}},
		"the key is set":   {northbound, []string{"10.0.0.102", "10.0.0.101", "10.0.0.101"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := (&centrals{}).stand(t)

			err := runInstall(t, running(tc.connection, newer, newer, newer), action(t, three))
			if err != nil {
				t.Fatal(err)
			}

			for i, instance := range instances {
				want := []string{"26.09", fmt.Sprintf("10.0.0.10%d", i+1), tc.joins[i], northbound, southbound}
				if !slices.Equal(c.args[instance], want) {
					t.Errorf("install.sh got %q in %s, want %q", c.args[instance], instance, want)
				}
			}
		})
	}
}

func TestTheCentralsTakeTheOldestMembersSeries(t *testing.T) {
	setVersions(t, map[string]string{
		older:          "1:26.03.2-amd64-debian13-202608042227",
		newer:          "1:26.09.0-amd64-debian13-202609211807",
		"202612250000": "26.09.0-1",
	})

	for name, tc := range map[string]struct {
		releases []string
		series   string
		err      string
	}{
		"one release":               {releases: []string{newer, newer, newer}, series: "26.09"},
		"two releases":              {releases: []string{newer, older, newer}, series: "26.03"},
		"a version of another form": {releases: []string{"202612250000"}, err: `release 202612250000 has ovn-host "26.09.0-1", and its series is read from one such as 1:26.09.0-1`},
		"a member that wasn't read": {releases: []string{newer, "", newer}, err: "the release node-2 runs isn't known, so neither is which OVN the centrals may have"},
	} {
		t.Run(name, func(t *testing.T) {
			c := (&centrals{}).stand(t)

			got := ""

			err := runInstall(t, running("", tc.releases...), action(t, three))
			if err != nil {
				got = err.Error()
			}

			if got != tc.err {
				t.Errorf("the step's error is %q, want %q", got, tc.err)
			}

			if tc.err != "" {
				if len(c.ran) != 0 || !plan.IsUnsent(err) {
					t.Errorf("install.sh ran in %q, want it in none and an error that says so", c.ran)
				}

				return
			}

			for _, instance := range instances {
				if len(c.args[instance]) == 0 || c.args[instance][0] != tc.series {
					t.Errorf("install.sh got %q in %s, want the series %s", c.args[instance], instance, tc.series)
				}
			}
		})
	}
}

func TestInstallsOneAtATimeOnceTheKeyIsSet(t *testing.T) {
	setVersions(t, map[string]string{newer: "1:26.09.0-amd64-debian13-202609211807"})

	t.Run("the key is unset", func(t *testing.T) {
		var all sync.WaitGroup

		all.Add(len(instances))

		// Each waits for the others, which only an install in all three at once passes.
		c := (&centrals{script: func(string, []string, io.Writer) int {
			all.Done()

			together := make(chan struct{})

			go func() {
				all.Wait()
				close(together)
			}()

			select {
			case <-together:
				return 0
			case <-time.After(10 * time.Second):
				return 1
			}
		}}).stand(t)

		err := runInstall(t, running("", newer, newer, newer), action(t, three))
		if err != nil || c.most != len(instances) {
			t.Fatalf("%d installs ran at once, %v, want all three", c.most, err)
		}
	})

	for name, tc := range map[string]struct {
		down  []string // the centrals that aren't up as the step begins
		fails string   // the central whose install fails
		ran   []string
	}{
		"every central is up":       {ran: instances},
		"one is new":                {down: []string{"ovn-central-2"}, ran: []string{"ovn-central-2", "ovn-central-1", "ovn-central-3"}},
		"one that is up then fails": {fails: "ovn-central-2", ran: []string{"ovn-central-1", "ovn-central-2"}},
		"the one that is new fails": {down: []string{"ovn-central-3"}, fails: "ovn-central-3", ran: []string{"ovn-central-3"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := (&centrals{down: tc.down, script: func(instance string, _ []string, _ io.Writer) int {
				if instance == tc.fails {
					return 1
				}

				return 0
			}}).stand(t)

			err := runInstall(t, running(northbound, newer, newer, newer), action(t, three))
			if (err != nil) != (tc.fails != "") {
				t.Errorf("the step returned %v", err)
			}

			if c.most != 1 || !slices.Equal(c.ran, tc.ran) {
				t.Errorf("install.sh ran in %q, %d at once, want %q one after another", c.ran, c.most, tc.ran)
			}
		})
	}
}

func TestInstallNamesTheCentralThatFailed(t *testing.T) {
	setVersions(t, map[string]string{newer: "1:26.09.0-amd64-debian13-202609211807"})

	var printed []string
	for i := range 25 {
		printed = append(printed, fmt.Sprintf("line %d", i+1))
	}

	for _, connection := range []string{"", northbound} {
		(&centrals{script: func(instance string, _ []string, stderr io.Writer) int {
			if instance != "ovn-central-2" {
				return 0
			}

			_, _ = io.WriteString(stderr, strings.Join(printed, "\n"))

			return 3
		}}).stand(t)

		var log []string

		a := action(t, three)
		a.Log = func(lines ...string) { log = append(log, lines...) }

		err := runInstall(t, running(connection, newer, newer, newer), a)

		want := "install.sh in ovn-central-2 exited with 3. Its stderr ended with: " + strings.Join(printed[5:], "\n")
		if !plan.IsFinal(err) || err.Error() != want {
			t.Errorf("the step returned %v, want a final error\n%s", err, want)
		}

		if !slices.Contains(log, "ovn-central-2 stderr: line 1") {
			t.Errorf("the run's log has %q, want each line with its central", log)
		}
	}
}

func TestAddressesComeFromTheStagedCopy(t *testing.T) {
	setVersions(t, map[string]string{newer: "1:26.09.0-amd64-debian13-202609211807"})

	const swapped = `ovn_central_addresses = ["10.0.0.7", "10.0.0.6", "10.0.0.5"]`

	c := (&centrals{}).stand(t)

	err := runInstall(t, running("", newer, newer, newer), action(t, swapped))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"26.09", "10.0.0.6", "10.0.0.7", "tcp:10.0.0.7:6641,tcp:10.0.0.6:6641,tcp:10.0.0.5:6641", "tcp:10.0.0.7:6642,tcp:10.0.0.6:6642,tcp:10.0.0.5:6642"}
	if !slices.Equal(c.args["ovn-central-2"], want) {
		t.Errorf("install.sh got %q in ovn-central-2, want %q", c.args["ovn-central-2"], want)
	}

	database, err := southboundOf(t.Context(), action(t, swapped))
	if err != nil || database != want[4] {
		t.Errorf("the members' OVN service gets the database %q, %v, want %q", database, err, want[4])
	}

	for name, environment := range map[string]string{
		"without the addresses": `members = ["node-1"]`,
		"with two of them":      `ovn_central_addresses = ["10.0.0.7", "10.0.0.6"]`,
	} {
		c := (&centrals{}).stand(t)

		err := runInstall(t, running("", newer, newer, newer), action(t, environment))
		if !plan.IsUnsent(err) || len(c.ran) != 0 || !strings.Contains(err.Error(), "ovn_central_addresses") {
			t.Errorf("%s the step returned %v and ran install.sh in %q, want an error that names ovn_central_addresses", name, err, c.ran)
		}
	}
}

// stub is every command install.sh runs, each under its own name. The package's index has VERSIONS once Zabbly's repository is set up, and dpkg has ovn-central at INSTALLED. STATUS and LEADER are what both databases say once ovn-central is installed. With KEYLESS the key can't be downloaded, and with UNREACHABLE the repository can't be read. INTERRUPTED is an instance that an earlier run left with an apt-get at work.
const stub = `#!/bin/sh
ran="${0##*/} $*"
echo "$ran" >> "$HOST/ran"

fail() { echo "$1" >&2; exit 100; }
running() { [ -n "$INTERRUPTED" ] && [ ! -e "$HOST/waited" ]; }

case "$ran" in
"pgrep -x apt-get") running; exit ;;
"sleep "*) : > "$HOST/waited" ;;
"dpkg "* | "apt-get "*) running && fail "E: Could not get lock /var/lib/dpkg/lock-frontend" ;;
esac

case "$ran" in
"dpkg-query "*" ovn-central") [ -z "$INSTALLED" ] || echo "ii $INSTALLED" ;;
"apt-get install "*" ovn-central="*)
	[ -e "$HOST/etc/default/ovn-central" ] || fail "the databases start without being told of the others"
	: > "$HOST/installed" ;;
"curl "*) [ -z "$KEYLESS" ] || fail "curl: (22) The requested URL returned error: 503" ;;
"apt-get update --error-on=any") [ -z "$UNREACHABLE" ] || fail "E: Failed to fetch https://pkgs.zabbly.com/ovn/stable" ;;
"apt-cache madison ovn-central")
	[ -e "$HOST/etc/apt/sources.list.d/zabbly-ovn.list" ] || exit 0
	for version in $VERSIONS; do echo "ovn-central | $version | https://pkgs.zabbly.com/ovn/stable trixie/main amd64 Packages"; done ;;
"ovs-appctl "*)
	[ -n "$INSTALLED" ] || [ -e "$HOST/installed" ] || fail "ovs-appctl: cannot connect"
	echo "Status: ${STATUS:-cluster member}"
	echo "Leader: ${LEADER:-self}" ;;
esac
`

// stubHost has the step run install.sh on this machine with env, a directory in place of / and no command but the stubs, and is the directory, whose file ran has what they ran.
func stubHost(t *testing.T, env ...string) string {
	t.Helper()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}

	host, bin := t.TempDir(), t.TempDir()

	for _, name := range []string{"apt-cache", "apt-get", "curl", "dpkg", "dpkg-query", "ovs-appctl", "pgrep", "sleep"} {
		err := os.WriteFile(filepath.Join(bin, name), []byte(stub), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range []string{"apt/sources.list.d", "apt/preferences.d", "default"} {
		err := os.MkdirAll(filepath.Join(host, "etc", dir), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}

	saved := execute

	t.Cleanup(func() { execute = saved })

	execute = func(ctx context.Context, _ *plan.Action, _ *model.Cluster, _ string, command []string, stdout, stderr io.Writer) (int, error) {
		args := slices.Clone(command[1:])
		args[1] = strings.ReplaceAll(args[1], "/etc/", host+"/etc/")

		cmd := exec.CommandContext(ctx, sh, args...)
		cmd.Env = append([]string{"PATH=" + bin, "HOST=" + host}, env...)
		cmd.Stdout, cmd.Stderr = stdout, stderr

		err := cmd.Run()

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}

		return 0, err
	}

	return host
}

func TestInstallScript(t *testing.T) {
	const (
		listed    = "VERSIONS=1:27.03.0-1 1:26.09.1-1 1:26.09.0-1 1:26.03.2-1 25.03.0-1"
		installed = "apt-get install -y -o Dpkg::Use-Pty=0 -o Dpkg::Options::=--force-confold ovn-central=1:26.09.1-1 ovn-common=1:26.09.1-1 openvswitch-common"
		creates   = `OVN_CTL_OPTS="--db-nb-cluster-local-addr=10.0.0.101 --db-sb-cluster-local-addr=10.0.0.101 `
		joins     = creates + "--db-nb-cluster-remote-addr=10.0.0.102 --db-sb-cluster-remote-addr=10.0.0.102 "
		oldPin    = "Package: ovn-central ovn-common\nPin: version 1:26.03.*\nPin-Priority: 900\n"
		newPin    = "Package: ovn-central ovn-common\nPin: version 1:26.09.*\nPin-Priority: 900\n"
		rest      = "--db-nb-create-insecure-remote=yes --db-sb-create-insecure-remote=yes --ovn-northd-nb-db=" + northbound + " --ovn-northd-sb-db=" + southbound + "\"\n"
	)

	for _, tc := range []struct {
		name      string
		env       []string
		join      string
		installed string // the line that installs OVN, "" where none does
		options   string
		err       string // how what it prints on stderr ends
		code      int
	}{
		{name: "the first central", env: []string{listed}, installed: installed, options: creates + rest},
		{name: "a central that joins", env: []string{listed}, join: "10.0.0.102", installed: installed, options: joins + rest},
		{name: "a central that works", env: []string{listed, "INSTALLED=1:26.09.0-1"}, join: "10.0.0.102", options: joins + rest},
		{name: "a central of an older series", env: []string{listed, "INSTALLED=1:26.03.2-1"}, installed: installed, options: creates + rest},
		{name: "an earlier run was interrupted", env: []string{listed, "INTERRUPTED=1"}, installed: installed, options: creates + rest},
		{name: "the repository lacks the series", env: []string{"VERSIONS=1:27.03.0-1 1:26.090.0-1 26.09.0-1"}, options: creates + rest, code: 3, err: "pkgs.zabbly.com has no OVN 26.09, the series the members run. Update the members first"},
		{name: "the key can't be downloaded", env: []string{listed, "KEYLESS=1"}, options: creates + rest, code: 100, err: "curl: (22) The requested URL returned error: 503"},
		{name: "the repository can't be reached", env: []string{listed, "UNREACHABLE=1"}, options: creates + rest, code: 100, err: "E: Failed to fetch https://pkgs.zabbly.com/ovn/stable"},
		{name: "the databases don't join", env: []string{listed, "STATUS=joining cluster", "LEADER=unknown"}, installed: installed, options: creates + rest, code: 4, err: "the databases aren't up within a minute, OVN_Northbound: joining cluster, leader unknown. OVN_Southbound: joining cluster, leader unknown"},
		{name: "the databases have no leader", env: []string{listed, "LEADER=unknown"}, installed: installed, options: creates + rest, code: 4, err: "the databases aren't up within a minute, OVN_Northbound: cluster member, leader unknown. OVN_Southbound: cluster member, leader unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := stubHost(t, tc.env...)

			err := os.WriteFile(filepath.Join(host, "etc/apt/preferences.d/ovn"), []byte(oldPin), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			var stderr strings.Builder

			command := []string{"sh", "-c", installScript, "install.sh", "26.09", "10.0.0.101", tc.join, northbound, southbound}

			code, err := execute(t.Context(), nil, nil, "ovn-central-1", command, io.Discard, &stderr)
			if err != nil || code != tc.code || !strings.HasSuffix(strings.TrimSpace(stderr.String()), tc.err) {
				t.Errorf("install.sh exited with %d, %v, and printed\n%s\nwant %d and an end of\n%s", code, err, &stderr, tc.code, tc.err)
			}

			options := read(t, host, "etc/default/ovn-central")
			if options != tc.options {
				t.Errorf("/etc/default/ovn-central is\n%s\nwant\n%s", options, tc.options)
			}

			// The pin moves with the package alone, so whatever ends the script before the install leaves the old one.
			wantPin := oldPin
			if tc.installed != "" {
				wantPin = newPin
			}

			pin := read(t, host, "etc/apt/preferences.d/ovn")
			if pin != wantPin {
				t.Errorf("the pin is\n%s\nwant\n%s", pin, wantPin)
			}

			ran := strings.Split(read(t, host, "ran"), "\n")

			installs := slices.DeleteFunc(slices.Clone(ran), func(line string) bool { return !strings.Contains(line, "ovn-central=") })
			if strings.Join(installs, "\n") != tc.installed {
				t.Errorf("the script installed OVN with %q, want %q", installs, tc.installed)
			}

			// A central that works has nothing fetched for it and nothing restarted.
			if tc.name == "a central that works" && slices.ContainsFunc(ran, func(line string) bool { return strings.HasPrefix(line, "apt-get ") }) {
				t.Errorf("the script ran %q in a central that works, want no apt-get", ran)
			}
		})
	}
}

func TestInstallScriptSaysWhetherACentralIsUp(t *testing.T) {
	for name, tc := range map[string]struct {
		env []string
		up  bool
	}{
		"both databases have a leader": {[]string{"INSTALLED=1:26.09.0-1"}, true},
		"no database runs":             {nil, false},
		"they have no leader":          {[]string{"INSTALLED=1:26.09.0-1", "LEADER=unknown"}, false},
		"they left their cluster":      {[]string{"INSTALLED=1:26.09.0-1", "STATUS=left cluster"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			host := stubHost(t, tc.env...)

			code, err := execute(t.Context(), nil, nil, "ovn-central-1", []string{"sh", "-c", installScript, "install.sh"}, io.Discard, io.Discard)
			if err != nil || (code == 0) != tc.up {
				t.Errorf("install.sh without arguments exited with %d, %v, want up to be %t", code, err, tc.up)
			}

			for line := range strings.SplitSeq(strings.TrimSpace(read(t, host, "ran")), "\n") {
				if !strings.HasPrefix(line, "ovs-appctl ") {
					t.Errorf("the script ran %q, want it only to ask the databases", line)
				}
			}
		})
	}
}

// read is the content of a file under host.
func read(t *testing.T, host, name string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(host, name))
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}
