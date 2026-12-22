package cli_test

import (
	"os"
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

func TestInitInsideAnAdapter(t *testing.T) {
	refusesInit(t, cli.Config{Dir: "/x/virga"}, "this repository has virga/ already, at /x/virga")
}

func TestInitRefusesWhatIsntACheckout(t *testing.T) {
	for _, path := range []string{".", "/dev/null"} {
		refusesInit(t, cli.Config{}, "isn't a checkout of hosaka.cc/virga", "--virga", path)
	}
}

func TestInitRefusesABadName(t *testing.T) {
	cli.SetVersion(t, "v0.3.1")
	refusesInit(t, cli.Config{}, `"Not A Name" can't name a topology, which has lower-case letters, digits and hyphens and starts with a letter or a digit. Give --name`, "--name", "Not A Name")
}
