package controller

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

const satellite = "1.35.3"

// entries are what the module adds to a bootstrap from founder, with satellite staged on every node.
func entries(founder string) []plan.Entry {
	c := model.New()
	members := map[string]linstor.Member{}

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[node] = model.Node{}
		members[node] = linstor.Member{Staged: satellite}
	}

	c.SetPart("linstor", &linstor.State{Members: members})

	p := plan.New(nil)
	Module{}.Controller(p, c, cluster.BootstrapArgs{Founder: founder})

	return p.Entries()
}

// action is what a step works with, on a staged copy whose placement file has the controller on member.
func action(t *testing.T, member string) *plan.Action {
	t.Helper()

	root := t.TempDir()

	err := os.WriteFile(filepath.Join(root, placementFile), []byte("linstor_controller_member = \""+member+"\"\napp_member = \"node-2\"\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	return &plan.Action{
		Target: &module.Target{},
		Log:    func(...string) {},
		Workspace: func(context.Context) (*seam.Workspace, error) {
			return seam.NewWorkspace(root, root, t.TempDir(), nil, seam.Facts{}, nil), nil
		},
	}
}

func TestControllerEntries(t *testing.T) {
	var names []string
	for _, e := range entries("node-1") {
		names = append(names, e.Name())
	}

	want := []string{
		"the controller's placement names the founder",
		"tofu apply -target=incus_instance.linstor_controller",
		"install linstor-controller 1.35.3",
		"tofu apply -target=incus_server.linstor",
	}

	if !slices.Equal(names, want) {
		t.Fatalf("the entries are %q, want %q", names, want)
	}
}

func TestPlacementMustNameTheFounder(t *testing.T) {
	a := action(t, "node-1")

	err := entries("node-1")[0].Step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("with the founder node-1: %v", err)
	}

	err = entries("node-2")[0].Step.Do(t.Context(), a)
	if err == nil || !plan.IsFinal(err) {
		t.Fatalf("with the founder node-2 the step returned %v, want a final error", err)
	}

	for _, part := range []string{"node-1", "node-2", "--founder", placementFile} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("the error is %q, want one with %q", err, part)
		}
	}
}

// stub is every command install.sh runs, each under its own name. LINBIT's repository is there once tee has written its list. INTERRUPTED is a host that an earlier run left with an apt-get at work and packages to configure. BROKEN is one whose packages dpkg can't configure: with package an install that names LINSTOR's repairs them, with dependency only --fix-broken does. NO_ROOM is a disk that dpkg can't unpack LINSTOR's packages on. READS_STDIN has apt-get and dpkg read all of their stdin.
const stub = `#!/bin/sh
ran="${0##*/} $*"
echo "$ran" >> "$HOST/ran"
list="$HOST/sources.list.d/linbit.list"

fail() { echo "$1" >&2; exit 100; }
running() { [ -n "$INTERRUPTED" ] && [ ! -e "$HOST/waited" ]; }
broken() { [ -n "$BROKEN" ] && [ ! -e "$HOST/repaired" ]; }
pinned() { while read -r line; do [ "$line" != "Pin: version 1.35.3-*" ] || return 0; done < "$HOST/preferences.d/linstor"; return 1; }

case "$ran" in
"pgrep -x apt-get") running; exit ;;
"sleep "*) : > "$HOST/waited" ;;
"dpkg "* | "apt-get "*)
	running && fail "E: Could not get lock /var/lib/dpkg/lock-frontend"
	[ -z "$READS_STDIN" ] || while read -r _; do :; done ;;
esac

case "$ran" in
"apt-get install "*)
	[ -z "$INTERRUPTED" ] || [ -e "$HOST/configured" ] || fail "E: dpkg was interrupted"
	if broken; then
		case "$BROKEN $ran" in
		"package "*" linstor-controller="*) ;;
		"dependency "*" --fix-broken"*) [ ! -e "$list" ] || pinned || fail "the repair takes the newest" ;;
		*) fail "E: Unmet dependencies" ;;
		esac
	fi ;;
esac

case "$ran" in
"apt-get install --simulate "*) ;;
"apt-get install "*)
	: > "$HOST/repaired"
	case "$NO_ROOM $ran" in
	"1 "*" linstor-controller="*)
		echo "failed to write (No space left on device)"
		fail "E: Sub-process /usr/bin/dpkg returned an error code (1)" ;;
	esac ;;
"dpkg --configure -a")
	: > "$HOST/configured"
	broken && fail "dependency problems - leaving unconfigured"
	exit 0 ;;
"tee "*) while read -r line; do echo "$line"; done > "$1" ;;
"apt-get update"*)
	[ -n "$UNREACHABLE" ] && [ -e "$list" ] || exit 0
	[ "$ran" = "apt-get update --error-on=any" ] && fail "E: Failed to fetch http://packages.linbit.com/public"
	echo "W: Failed to fetch http://packages.linbit.com/public" >&2 ;;
"apt-cache madison linstor-controller")
	[ -z "$UNREACHABLE" ] && [ -e "$list" ] || exit 0
	for version in $LISTED; do echo "linstor-controller | $version | http://packages.linbit.com/public trixie/misc amd64 Packages"; done ;;
esac
`

// setExecute has the install step run its command with run until the test ends.
func setExecute(t *testing.T, run func(ctx context.Context, command []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)) {
	t.Helper()

	saved := execute

	t.Cleanup(func() { execute = saved })

	execute = func(ctx context.Context, _ *plan.Action, _ *model.Cluster, command []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		return run(ctx, command, stdin, stdout, stderr)
	}
}

// stubHost has the install step run install.sh on this machine with env, a directory in place of /etc/apt and no command but the stubs, and is the directory, whose file ran has what they ran.
func stubHost(t *testing.T, env ...string) string {
	t.Helper()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}

	host, bin := t.TempDir(), t.TempDir()

	for _, name := range []string{"apt-cache", "apt-get", "curl", "dpkg", "gpg", "pgrep", "sleep", "systemctl", "tee"} {
		err := os.WriteFile(filepath.Join(bin, name), []byte(stub), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range []string{"sources.list.d", "preferences.d"} {
		err := os.Mkdir(filepath.Join(host, dir), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}

	setExecute(t, func(ctx context.Context, command []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		args := slices.Clone(command[1:])
		args[1] = strings.ReplaceAll(args[1], "/etc/apt/", host+"/")

		cmd := exec.CommandContext(ctx, sh, args...)
		cmd.Env = append([]string{"PATH=" + bin, "HOST=" + host}, env...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr

		err := cmd.Run()

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}

		return 0, err
	})

	return host
}

func TestInstallScript(t *testing.T) {
	const lacks = "packages.linbit.com has no linstor-controller 1.35.3"

	installed := []string{"apt-get install -y -o Dpkg::Use-Pty=0 linstor-controller=1.35.3-1 linstor-common=1.35.3-1 linstor-client", "systemctl enable --now linstor-controller"}

	for _, tc := range []struct {
		name      string
		env       []string
		again     bool // an earlier run set LINBIT's repository up
		installed []string
		err       string // how the step's error ends, "" for none
		logged    string
	}{
		{name: "the version is listed", env: []string{"LISTED=1.36.0-1 1.35.30-1 1.35.3-1 1.35.2-1"}, installed: installed},
		{name: "only near versions are listed", env: []string{"LISTED=1.36.0-1 1.35.30-1 1.35.2-1"}, err: "exited with 3. Its stderr ended with: " + lacks},
		{name: "the repository can't be reached", env: []string{"LISTED=1.35.3-1", "UNREACHABLE=1"}, err: "exited with 100. Its stderr ended with: E: Failed to fetch http://packages.linbit.com/public"},
		{name: "an earlier run was interrupted", env: []string{"LISTED=1.35.3-1", "INTERRUPTED=1"}, installed: installed, logged: "install.sh stderr: waiting for the apt-get that is already running"},
		{name: "a package is half installed", env: []string{"LISTED=1.36.0-1 1.35.3-1", "BROKEN=package"}, again: true, installed: installed},
		{name: "a package lacks a dependency", env: []string{"LISTED=1.36.0-1 1.35.3-1", "BROKEN=dependency"}, again: true, installed: slices.Concat([]string{"apt-get install -y -o Dpkg::Use-Pty=0 --fix-broken --no-remove"}, installed)},
		{name: "a tool lacks a dependency", env: []string{"LISTED=1.36.0-1 1.35.3-1", "BROKEN=dependency"}, installed: slices.Concat([]string{"apt-get install -y -o Dpkg::Use-Pty=0 --fix-broken --no-remove"}, installed)},
		{name: "the disk is full", env: []string{"LISTED=1.35.3-1", "NO_ROOM=1"}, installed: installed[:1], err: "failed to write (No space left on device)\nE: Sub-process /usr/bin/dpkg returned an error code (1)"},
		{name: "apt-get and dpkg read all of stdin", env: []string{"LISTED=1.35.3-1", "READS_STDIN=1"}, installed: installed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log []string

			a := action(t, "node-1")
			a.Log = func(lines ...string) { log = append(log, lines...) }
			host := stubHost(t, tc.env...)

			if tc.again {
				err := os.WriteFile(filepath.Join(host, "sources.list.d", "linbit.list"), nil, 0o600)
				if err != nil {
					t.Fatal(err)
				}
			}

			err := entries("node-1")[2].Step.Do(t.Context(), a)
			if (err == nil) != (tc.err == "") || err != nil && !strings.HasSuffix(err.Error(), tc.err) {
				t.Errorf("the step returned %v, want an error that ends with %q", err, tc.err)
			}

			ran, err := os.ReadFile(filepath.Join(host, "ran"))
			if err != nil {
				t.Fatal(err)
			}

			got := slices.DeleteFunc(strings.Split(string(ran), "\n"), func(line string) bool {
				installs := strings.HasPrefix(line, "apt-get install -y ") && !strings.HasSuffix(line, " ca-certificates curl gpg")

				return !installs && !strings.HasPrefix(line, "systemctl ")
			})
			if !slices.Equal(got, tc.installed) {
				t.Errorf("the script installed with %q, want %q", got, tc.installed)
			}

			_, err = os.Stat(filepath.Join(host, "preferences.d", "linstor"))
			if (err == nil) != (len(tc.installed) > 0) {
				t.Errorf("the pin's file gives %v, want one only for a version the script installs", err)
			}

			if tc.logged != "" && !slices.Contains(log, tc.logged) {
				t.Errorf("the log is %q, want it to have %q", log, tc.logged)
			}
		})
	}
}

func TestInstallThatEndsAtTheDeadlineIsDone(t *testing.T) {
	setExecute(t, func(context.Context, []string, io.Reader, io.Writer, io.Writer) (int, error) { return 0, nil })

	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()

	err := entries("node-1")[2].Step.Do(ctx, action(t, "node-1"))
	if err != nil {
		t.Fatalf("with exit code 0 after the deadline the step returned %v, want it done", err)
	}
}

func TestInstallRunsAgainAfterAFailure(t *testing.T) {
	step := entries("node-1")[2].Step
	if step.Done != nil {
		t.Fatal("the step has a Done, want the operation's record to decide whether it ran")
	}

	for _, run := range []struct {
		code   int
		stderr string
	}{
		{3, "W: a warning\npackages.linbit.com has no linstor-controller 1.35.3\n"},
		{100, "E: dpkg was interrupted"},
		{0, "W: a warning\n"},
	} {
		setExecute(t, func(_ context.Context, command []string, stdin io.Reader, _, stderr io.Writer) (int, error) {
			input, err := io.ReadAll(stdin)
			if err != nil || len(input) != 0 {
				t.Errorf("stdin has %d bytes, %v, want none", len(input), err)
			}

			if !slices.Equal(command, []string{"sh", "-c", installScript, "install.sh", satellite}) {
				t.Errorf("the command is %q", command)
			}

			_, err = io.WriteString(stderr, run.stderr)

			return run.code, err
		})

		err := step.Do(t.Context(), action(t, "node-1"))
		if run.code == 0 {
			if err != nil {
				t.Fatalf("with exit code 0: %v", err)
			}

			continue
		}

		if !plan.IsFinal(err) || !strings.HasSuffix(err.Error(), strings.TrimSpace(run.stderr)) {
			t.Fatalf("with exit code %d the step returned %v, want a final error that ends with %q", run.code, err, run.stderr)
		}
	}
}

// staging is a cluster whose members staged the satellite version from release, with LINSTOR's controller still on satellite.
func staging(version, release string) *model.Cluster {
	c := model.New()
	c.Server, c.Members = &model.Server{}, map[string]model.Member{}
	nodes, members := map[string]incusos.Node{}, map[string]linstor.Member{}

	for _, name := range []string{"node-1", "node-2", "node-3"} {
		c.Members[name] = model.Member{}
		nodes[name] = incusos.Node{
			Release: "202612192303", NextRelease: "202612240411",
			Applications: map[string]incusos.Application{"incus-linstor": {Version: release}},
		}

		members[name] = linstor.Member{Staged: version}
	}

	c.SetPart("incusos", &incusos.State{Nodes: nodes})
	c.SetPart("linstor", &linstor.State{
		Controller: linstor.Controller{Connection: "http://10.0.0.101:3370", Version: satellite},
		Members:    members,
	})
	c.SetPart("cluster", &cluster.State{Instances: []cluster.Instance{
		{Project: "other", Name: instance, Member: "node-2", Status: "Stopped"},
		{Project: "default", Name: instance, Member: "node-1", Status: "Running"},
	}})

	return c
}

func TestUpgradeController(t *testing.T) {
	const newer = "1.36.0"

	planned := staging(satellite, "202612192303")

	p := plan.New(nil)
	Module{}.UpgradeController(p, planned, incusos.UpdateArgs{})

	all := p.Entries()
	if len(all) != 1 || all[0].Name() != "upgrade LINSTOR's controller" {
		t.Fatalf("the update gets %d entries, want the one step", len(all))
	}

	step := all[0].Step
	if step.Deadline != 5*time.Minute {
		t.Errorf("the controller has %s to answer after the install, want the 5 minutes of the wait after it", step.Deadline)
	}

	newest := staging(newer, "202612240411")
	a := action(t, "node-1")
	a.Target.Earlier = newest

	for _, c := range []*model.Cluster{planned, newest} {
		if step.Done(c) == nil {
			t.Error("the step is done before the controller runs the staged version")
		}
	}

	var ran []string

	code, stderr := 0, ""

	setExecute(t, func(_ context.Context, command []string, _ io.Reader, _, w io.Writer) (int, error) {
		ran = command
		_, err := io.WriteString(w, stderr)

		return code, err
	})

	err := step.Do(t.Context(), a)
	if err != nil || !slices.Equal(ran, []string{"sh", "-c", installScript, "install.sh", newer}) {
		t.Fatalf("the step ran %q and returned %v, want install.sh with %s", ran, err, newer)
	}

	linstor.From(newest).Controller.Version = newer

	err = step.Done(newest)
	if err != nil {
		t.Errorf("with the controller on %s the step isn't done: %v", newer, err)
	}

	code, stderr = 3, "packages.linbit.com has no linstor-controller 1.36.0\n"

	err = step.Do(t.Context(), a)
	if !plan.IsFinal(err) || !strings.HasSuffix(err.Error(), strings.TrimSpace(stderr)) {
		t.Errorf("with exit code 3 the step returned %v, want a final error that ends with %q", err, stderr)
	}
}

func TestAnUpgradeInAStoppedInstance(t *testing.T) {
	const starts = "linstor-controller isn't running. Start it with incus start <remote>:linstor-controller, then resume the operation"

	planned := staging(satellite, "202612192303")

	for name, tc := range map[string]struct {
		status string
		member model.MemberStatus // of node-1, where the instance is
		want   string             // "" where the install runs
	}{
		"stopped":                               {"Stopped", model.Online, starts},
		"stopped on a member that is Evacuated": {"Stopped", model.Evacuated, "linstor-controller isn't running. Bring it back with incus cluster restore <remote>:node-1, then resume the operation"},
		"started again":                         {"Running", model.Online, ""},
	} {
		t.Run(name, func(t *testing.T) {
			installed := false

			setExecute(t, func(context.Context, []string, io.Reader, io.Writer, io.Writer) (int, error) {
				installed = true

				return 0, nil
			})

			a := action(t, "node-1")
			a.Target.Earlier = staging("1.36.0", "202612240411")
			a.Target.Earlier.Members["node-1"] = model.Member{Status: tc.member}
			cluster.From(a.Target.Earlier).Instances[1].Status = tc.status

			// The step is the same one on a resume.
			err := upgradeStep(planned).Do(t.Context(), a)
			if installed != (tc.want == "") {
				t.Errorf("the install ran: %t, want %t", installed, tc.want == "")
			}

			if tc.want == "" && err != nil || tc.want != "" && (!plan.IsFinal(err) || err.Error() != tc.want) {
				t.Errorf("the step returned %v, want a final %q", err, tc.want)
			}
		})
	}
}
