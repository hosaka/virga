package cli_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// importing is a Config whose Import is fn, with the remote Home of the Incus client at a server that nothing answers for, and the working directory is a new one.
func importing(t *testing.T, fn func(context.Context, cli.ImportInput) (cli.Imported, error)) cli.Config {
	t.Helper()

	cli.SetVersion(t, "v0.3.1")
	clientConfig(t, "remotes:\n  Home:\n    addr: https://127.0.0.1:1\n", nil)
	t.Chdir(t.TempDir())

	return cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference(), Import: fn}
}

// neverImports fails the test when virga init asks for the topology of a cluster.
func neverImports(t *testing.T) func(context.Context, cli.ImportInput) (cli.Imported, error) {
	t.Helper()

	return func(context.Context, cli.ImportInput) (cli.Imported, error) {
		t.Error("the cluster was read")

		return cli.Imported{}, errors.New("the cluster was read")
	}
}

func TestInitGivesTheImportItsInput(t *testing.T) {
	for want, args := range map[string][]string{
		"home":   {"init", "--cluster", "Home"},
		"second": {"--cluster", "Home", "init", "--name", "second"},
	} {
		var got cli.ImportInput

		c := importing(t, func(_ context.Context, in cli.ImportInput) (cli.Imported, error) {
			got = in

			return cli.Imported{}, errors.New("node-1 didn't answer")
		})

		code, stdout, stderr := runWith(t, c, args...)
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "Error: node-1 didn't answer\n") {
			t.Errorf("%v = %d, %q, %q, want 1 and the error of the import", args, code, stdout, stderr)
		}

		in, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}

		if got.Name != want || got.Dir != in || got.Target == nil || got.Target.Name != "Home" || got.Target.Topology != nil {
			t.Errorf("%v gave the import %+v, want the name %s, the directory %s and the target Home without a topology", args, got, want, in)
		}

		entries, err := os.ReadDir(".")
		if err != nil || len(entries) != 0 {
			t.Errorf("%v left %v, %v, want nothing", args, entries, err)
		}
	}
}

func TestInitPrintsEachReasonOfARefusedImport(t *testing.T) {
	c := importing(t, func(context.Context, cli.ImportInput) (cli.Imported, error) {
		return cli.Imported{}, cli.ImportRefusal{Err: errors.New("the topology can't describe this cluster:\nnode-2 is Offline\npool data has no source")}
	})

	code, stdout, stderr := runWith(t, c, "init", "--cluster", "Home")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "Error: the topology can't describe this cluster:\nnode-2 is Offline\npool data has no source\nlog: ") {
		t.Errorf("a refused import = %d, %q, %q, want 2 with each reason on a line", code, stdout, stderr)
	}
}

func TestInitRefusesBeforeItReadsTheCluster(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")

	for name, tt := range map[string]struct {
		change func(c *cli.Config)
		args   []string
		want   string
	}{
		"a virga directory with a build": {func(c *cli.Config) { c.Dir = "/x/virga" }, nil, "this repository has a virga/ directory already, at /x/virga"},
		"a virga directory without a go.mod": {func(*cli.Config) {
			err := os.Mkdir("virga", 0o755)
			if err != nil {
				t.Fatal(err)
			}
		}, nil, "/virga exists already"},
		"a name that no topology has":    {nil, []string{"--name", "Not A Name"}, "Give one with --name"},
		"what isn't a checkout":          {nil, []string{"--virga", missing}, "isn't the source code of hosaka.cc/virga"},
		"a build without a version":      {func(*cli.Config) { cli.SetVersion(t, "(devel)") }, nil, "Give the directory of that source code with --virga"},
		"a remote that the client lacks": {nil, []string{"--cluster", "nowhere"}, "no remote nowhere"},
		"an environment":                 {nil, []string{"--env", "lab"}, "virga init takes no --env"},
		"an empty name of a remote":      {nil, []string{"--cluster", "", "--name", "lab"}, "no remote"},
		"a binary that can't read one":   {func(c *cli.Config) { c.Import = nil }, nil, "Run the virga command itself, in a directory with no virga/ in it or in a parent directory"},
	} {
		t.Run(name, func(t *testing.T) {
			c := importing(t, neverImports(t))
			if tt.change != nil {
				tt.change(&c)
			}

			code, stdout, stderr := runWith(t, c, append([]string{"init", "--cluster", "Home"}, tt.args...)...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("init = %d, %q, %q, want 2 and %q", code, stdout, stderr, tt.want)
			}
		})
	}
}

func TestInitHelpDescribesTheImport(t *testing.T) {
	code, stdout, stderr := virga(t, "init", "--help")

	for _, want := range []string{
		"\nWith --cluster, ",
		"LINSTOR's controller couldn't be read",
		"the topology can't describe the cluster",
		"virga init --cluster home\n",
	} {
		if code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("init --help = %d, %q, %q, want %q in it", code, stdout, stderr, want)
		}
	}

	if strings.Contains(stdout, "--env ") {
		t.Errorf("init --help is\n%s\nwant no --env", stdout)
	}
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
