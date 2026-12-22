// Package virga runs routine operations on Incus and IncusOS clusters and tests them on a virtual copy.
package virga

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// Setup is what a binary is built with: its modules, the layers it knows above the engine's and the topology of its environments.
type Setup struct {
	Modules  []module.Module
	Layers   []layer.Layer
	Topology *topology.Topology
}

// Run runs the command line the binary was given, cancelled by cli.Interrupts: SIGINT, SIGTERM, and SIGHUP unless it's ignored. It exits with the command's exit code.
func Run(s Setup) {
	ctx, stop := signal.NotifyContext(context.Background(), cli.Interrupts()...)

	// Once the first signal cancelled ctx, a second has its default effect.
	context.AfterFunc(ctx, stop)

	c := cli.Config{Modules: s.Modules, Topology: s.Topology, Layers: s.Layers}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		c.Confirm = confirm
	}

	code := cli.Run(ctx, c, os.Args[1:], os.Stdout, os.Stderr)

	stop()
	os.Exit(code) //nolint:revive // Run is the binary's main.
}

// confirm prints the prompt to stderr and is whether the line read from stdin is yes. A line that can't be read isn't.
func confirm(prompt string) (bool, error) {
	_, _ = fmt.Fprint(os.Stderr, prompt)

	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr)

		return false, nil
	}

	return strings.TrimSpace(line) == "yes", nil
}
