package cli_test

import (
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// refusesInit fails the test unless virga init with c and args exits 2, says want and leaves the working directory empty.
func refusesInit(t *testing.T, c cli.Config, want string, args ...string) {
	t.Helper()

	t.Chdir(t.TempDir())

	c.Modules = []module.Module{incusos.Module{}, cluster.Module{}}
	c.Topology = topology.Reference()

	code, stdout, stderr := runWith(t, c, append([]string{"init"}, args...)...)
	if code != 2 || !strings.Contains(stderr, want) {
		t.Errorf("init %v = %d, %q, %q, want 2 and %q", args, code, stdout, stderr, want)
	}

	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 0 {
		t.Errorf("init %v left %v, %v, want nothing", args, entries, err)
	}
}

func TestInitNeedsAVersion(t *testing.T) {
	for _, version := range []string{"(devel)", "v0.3.1+dirty"} {
		cli.SetVersion(t, version)
		refusesInit(t, cli.Config{}, "--virga")
	}
}

func TestVersionOfABuild(t *testing.T) {
	adapter := debug.Module{Path: "lab/virga", Version: "(devel)"}

	for name, tt := range map[string]struct {
		info debug.BuildInfo
		want string
	}{
		"Virga's own build":                  {debug.BuildInfo{Main: debug.Module{Path: "hosaka.cc/virga", Version: "v0.1.0"}}, "v0.1.0"},
		"an adapter that pins a release":     {debug.BuildInfo{Main: adapter, Deps: []*debug.Module{{Path: "hosaka.cc/virga", Version: "v0.1.0"}}}, "v0.1.0"},
		"an adapter that uses a checkout":    {debug.BuildInfo{Main: adapter, Deps: []*debug.Module{{Path: "hosaka.cc/virga", Version: "v0.0.0", Replace: &debug.Module{Path: "../..", Version: "(devel)"}}}}, "(devel)"},
		"a build with no version":            {debug.BuildInfo{Main: debug.Module{Path: "hosaka.cc/virga"}}, "(devel)"},
		"a build without module information": {debug.BuildInfo{}, "(devel)"},
	} {
		got := cli.VersionOf(&tt.info)
		if got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
}

func TestVersionFlag(t *testing.T) {
	for version, want := range map[string]string{"v0.1.0-rc.1": "0.1.0-rc.1\n", "(devel)": "(devel)\n"} {
		cli.SetVersion(t, version)

		code, stdout, stderr := virga(t, "--version")
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("--version of %s = %d, %q, %q, want 0 and %q", version, code, stdout, stderr, want)
		}
	}

	for _, args := range [][]string{{"-v"}, {"version"}, {"cluster", "poweroff", "--version"}} {
		code, stdout, stderr := virga(t, args...)
		if code != 2 || stdout != "" {
			t.Errorf("%v = %d, %q, %q, want a usage error", args, code, stdout, stderr)
		}
	}
}

func TestInitInsideAnAdapter(t *testing.T) {
	refusesInit(t, cli.Config{Dir: "/x/virga"}, "this repository has a virga/ directory already, at /x/virga")
}

func TestInitRefusesWhatIsntACheckout(t *testing.T) {
	for _, path := range []string{".", "/dev/null"} {
		refusesInit(t, cli.Config{}, "isn't the source code of hosaka.cc/virga", "--virga", path)
	}
}

func TestInitRefusesABadName(t *testing.T) {
	cli.SetVersion(t, "v0.3.1")
	refusesInit(t, cli.Config{}, `"Not A Name" isn't a name for a topology. Use lower-case letters, digits and hyphens, and a letter or a digit first. Give one with --name`, "--name", "Not A Name")
}

func TestTestNeedsAnAdapter(t *testing.T) {
	const want = "Error: this repository has no virga/ directory. Use virga init to create one\n"

	code, stdout, stderr := virga(t, "test")
	if code != 2 || stderr != want {
		t.Errorf("test without virga/ = %d, %q, %q, want 2 and %q", code, stdout, stderr, want)
	}
}

func TestTestTakesNoTarget(t *testing.T) {
	code, stdout, stderr := virga(t, "test", "--cluster", "home")
	if code != 2 || !strings.Contains(stderr, "takes no --cluster") || !strings.Contains(stderr, "--help shows its usage") {
		t.Errorf("test with a target = %d, %q, %q, want a usage error", code, stdout, stderr)
	}
}

// renamed is the incusos module under another name.
type renamed struct {
	incusos.Module
	name string
}

func (r renamed) Name() string { return r.name }

func TestAModuleNamedTestIsRefused(t *testing.T) {
	for _, name := range []string{"test", "init"} {
		code, stdout, stderr := run(t, []module.Module{renamed{name: name}}, "status")

		want := "module " + name + " is named as Virga's own command virga " + name
		if code != 2 || !strings.Contains(stderr, want) {
			t.Errorf("a module named %s = %d, %q, %q, want 2 and %q", name, code, stdout, stderr, want)
		}
	}
}
